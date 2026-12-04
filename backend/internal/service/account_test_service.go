package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

// sseDataPrefix matches SSE data lines with optional whitespace after colon.
// Some upstream APIs return non-standard "data:" without space (should be "data: ").
var sseDataPrefix = regexp.MustCompile(`^data:\s*`)

const (
	testClaudeAPIURL            = "https://api.anthropic.com/v1/messages?beta=true"
	chatgptCodexAPIURL          = "https://chatgpt.com/backend-api/codex/responses"
	defaultAntigravityTestModel = "claude-sonnet-4-6"
)

// TestEvent represents a SSE event for account testing
type TestEvent struct {
	UpstreamStatusCode         int     `json:"upstream_status_code,omitempty"`
	UpstreamResponseReceived   *bool   `json:"upstream_response_received,omitempty"`
	ErrorResponseBody          *string `json:"error_response_body,omitempty"`
	ErrorResponseBodyTruncated bool    `json:"error_response_body_truncated,omitempty"`
	ErrorResponseBodyLimit     int64   `json:"error_response_body_limit,omitempty"`
	RequestedModel             string  `json:"requested_model,omitempty"`
	UpstreamModel              string  `json:"upstream_model,omitempty"`
	UpstreamResponseModel      string  `json:"upstream_response_model,omitempty"`
	UpstreamModelMismatch      *bool   `json:"upstream_model_mismatch,omitempty"`
	Type                       string  `json:"type"`
	Text                       string  `json:"text,omitempty"`
	Model                      string  `json:"model,omitempty"`
	Status                     string  `json:"status,omitempty"`
	Code                       string  `json:"code,omitempty"`
	ImageURL                   string  `json:"image_url,omitempty"`
	ImageRole                  string  `json:"image_role,omitempty"`
	ImagePairID                string  `json:"image_pair_id,omitempty"`
	ByteSize                   int64   `json:"byte_size,omitempty"`
	// AudioURL / VideoURL are data: or https URLs for in-browser media players.
	AudioURL string `json:"audio_url,omitempty"`
	VideoURL string `json:"video_url,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Data     any    `json:"data,omitempty"`
	Success  bool   `json:"success,omitempty"`
	Error    string `json:"error,omitempty"`
}

// AccountTestOptions carries optional media for admin connectivity tests.
// ImageDataURL / AudioDataURL are full data URLs (data:<mime>;base64,...).
type AccountTestOptions struct {
	ImageSize                     string
	GeminiAspectRatio             string `json:"gemini_aspect_ratio"`
	GeminiImageSize               string `json:"gemini_image_size"`
	ImageUpscale                  *bool
	ImageUpscaleSize              string
	ImageUpscaleQuality           string
	ImageUpscaleModel             string  `json:"image_upscale_model"`
	ImageUpscaleTextRestore       *string `json:"image_upscale_text_restore"`
	ImageUpscaleOriginal          *bool
	ImageUpscaleOutputFormat      *string
	ImageUpscaleOutputCompression *int
	ImageUpscaleBackground        *string
	Quality                       string
	OutputFormat                  string
	FrameCount                    *int
	FrameDurationMS               *int
	SVG                           *OpenAIImagesSVGOptions
	ImageDataURL                  string
	ImageDataURLs                 []string
	TextFiles                     []AccountTestTextFile
	AudioDataURL                  string
	textInput                     *accountTestTextInput
	accountSnapshot               *Account
	antigravityIDERoute           *antigravityIDEResolvedRoute
	maxOutputTokens               int
	requireCompleteResponse       bool
}

// ValidateImageOutputOptions limits admin probes without narrowing the public
// Images API's provider-specific frame duration range or author model access.
func (opts AccountTestOptions) ValidateImageOutputOptions() error {
	return opts.validateImageOutputOptions(false)
}

func (opts AccountTestOptions) validateImageOutputOptionsForAccount(account *Account) error {
	return opts.validateImageOutputOptions(account != nil && isOpenAIBackendImageRouteAccount(account))
}

func (opts AccountTestOptions) validateImageOutputOptions(webBackend bool) error {
	_, format, err := NormalizeAccountTestImageOutput(opts.Quality, opts.OutputFormat)
	if err != nil {
		return err
	}
	if opts.FrameCount != nil || opts.FrameDurationMS != nil {
		if format != "gif" {
			return fmt.Errorf("frame_count and frame_duration_ms require output_format=gif")
		}
		maxFrames, maxDuration := 16, 2000
		if webBackend {
			maxFrames, maxDuration = 120, 10000
		}
		if opts.FrameCount != nil && (*opts.FrameCount < 2 || *opts.FrameCount > maxFrames) {
			return fmt.Errorf("frame_count must be between 2 and %d", maxFrames)
		}
		if opts.FrameDurationMS != nil && (*opts.FrameDurationMS < 20 || *opts.FrameDurationMS > maxDuration) {
			return fmt.Errorf("frame_duration_ms must be between 20 and %d", maxDuration)
		}
	}
	if opts.SVG != nil {
		if webBackend {
			return fmt.Errorf("svg author options require the native Images endpoint")
		}
		if format != "svg" {
			return fmt.Errorf("svg author options require output_format=svg")
		}
		if strings.TrimSpace(opts.SVG.Model) == "" {
			return fmt.Errorf("svg.model must not be empty")
		}
		if opts.SVG.Reasoning != nil {
			switch strings.TrimSpace(opts.SVG.Reasoning.Effort) {
			case "none", "minimal", "low", "medium", "high", "xhigh", "max":
			default:
				return fmt.Errorf("invalid svg.reasoning.effort: expected none, minimal, low, medium, high, xhigh or max")
			}
		}
	}
	if isOpenAIImageAnimatedOrVectorFormat(format) && ((opts.ImageUpscale != nil && *opts.ImageUpscale) || (opts.ImageUpscaleOriginal != nil && *opts.ImageUpscaleOriginal)) {
		return fmt.Errorf("GIF/SVG output does not support image upscaling")
	}
	if !webBackend && format == "svg" && (strings.TrimSpace(opts.ImageDataURL) != "" || len(opts.ImageDataURLs) > 0) {
		return fmt.Errorf("SVG output supports single-image generation only, without reference images")
	}
	return nil
}

// ApplyImageUpscaleEncoding validates presence-sensitive admin controls using the
// same trusted policy as public requests, without changing enablement or size.
func (opts AccountTestOptions) ApplyImageUpscaleEncoding(task *OpenAIImageTask) error {
	options := ImageUpscaleOptions{Model: opts.ImageUpscaleModel, OutputCompression: opts.ImageUpscaleOutputCompression}
	if opts.ImageUpscaleTextRestore != nil {
		if *opts.ImageUpscaleTextRestore == "" {
			return fmt.Errorf("image_upscale_text_restore must not be empty")
		}
		options.TextRestore = *opts.ImageUpscaleTextRestore
	}
	if opts.ImageUpscaleOutputFormat != nil {
		if *opts.ImageUpscaleOutputFormat == "" {
			return fmt.Errorf("image_upscale_output_format must not be empty")
		}
		options.OutputFormat = *opts.ImageUpscaleOutputFormat
	}
	if opts.ImageUpscaleBackground != nil {
		if *opts.ImageUpscaleBackground == "" {
			return fmt.Errorf("image_upscale_background must not be empty")
		}
		options.Background = *opts.ImageUpscaleBackground
	}
	original := opts.ImageUpscaleOriginal != nil && *opts.ImageUpscaleOriginal
	explicitEncoding := opts.ImageUpscaleOutputFormat != nil || opts.ImageUpscaleOutputCompression != nil || opts.ImageUpscaleBackground != nil
	return task.SetOpenAIImageUpscaleOptions(original, options, explicitEncoding)
}

func firstAccountTestOptions(opts []AccountTestOptions) AccountTestOptions {
	if len(opts) == 0 {
		return AccountTestOptions{}
	}
	return opts[0]
}

// maxAccountTestMediaBytes caps inbound data-URL payloads for admin tests (~8 MiB).
const maxAccountTestMediaBytes = 8 << 20

const (
	defaultGeminiTextTestPrompt  = "hi"
	defaultGeminiImageTestPrompt = "Generate a cute orange cat astronaut sticker on a clean pastel background."
	defaultOpenAIImageTestPrompt = "Generate a cute orange cat astronaut sticker on a clean pastel background."
	defaultGrokImageTestPrompt   = "Generate a cute orange cat astronaut sticker on a clean pastel background."
	defaultGrokVideoTestPrompt   = "A red ball bouncing once on a white floor, short simple motion."
	defaultGrokSearchTestQuery   = "xAI Grok"
	defaultGrokTTSTestText       = "Hello from Sub2API account connectivity test."

	// Grok account-test modes (admin UI). Empty / default / text = Responses probe.
	// image/video may also be inferred from model_id when mode is default.
	AccountTestModeGrokText     = "text"
	AccountTestModeGrokImage    = "image"
	AccountTestModeGrokVideo    = "video"
	AccountTestModeGrokSearch   = "search"
	AccountTestModeGrokTTS      = "tts"
	AccountTestModeGrokSTT      = "stt"
	AccountTestModeGrokRealtime = "realtime"

	defaultGrokRealtimeTestModel = "grok-voice-latest"
	grokRealtimeProbeTimeout     = DefaultGrokRealtimeDialTimeout
)

// isOpenAIImageModel checks models supported by the OpenAI-compatible image routes.
func isOpenAIImageModel(model string) bool {
	return isOpenAIImageGenerationModel(model)
}

func isGrokVideoGenerationModel(model string) bool {
	return isGrokVideoBillingModel(model) ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "grok-video")
}

func normalizeGrokAccountTestMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case AccountTestModeGrokText:
		return AccountTestModeGrokText
	case AccountTestModeGrokImage:
		return AccountTestModeGrokImage
	case AccountTestModeGrokVideo:
		return AccountTestModeGrokVideo
	case AccountTestModeGrokSearch:
		return AccountTestModeGrokSearch
	case AccountTestModeGrokTTS:
		return AccountTestModeGrokTTS
	case AccountTestModeGrokSTT:
		return AccountTestModeGrokSTT
	case AccountTestModeGrokRealtime:
		return AccountTestModeGrokRealtime
	default:
		return AccountTestModeDefault
	}
}

// AccountTestService handles account testing operations
type AccountTestService struct {
	fireFlyAdobeAuth             *FireFlyAdobeAuthService
	fireFlyAdobeCredits          *FireFlyAdobeCreditsService
	accountRepo                  AccountRepository
	geminiTokenProvider          *GeminiTokenProvider
	claudeTokenProvider          *ClaudeTokenProvider
	grokTokenProvider            *GrokTokenProvider
	antigravityGatewayService    *AntigravityGatewayService
	antigravityIDEGatewayService *AntigravityIDEGatewayService
	antigravityIDETokenProvider  *AntigravityIDETokenProvider
	antigravityIDEManagement     *AntigravityIDEManagement
	kiroGatewayService           *KiroGatewayService
	rateLimitService             *RateLimitService
	httpUpstream                 HTTPUpstream
	openAITokenProvider          *OpenAITokenProvider
	proxyResolver                *ProxyResolver
	cfg                          *config.Config
	settingService               *SettingService
	tlsFPProfileService          *TLSFingerprintProfileService
	modelMetadataRegistryMu      sync.Mutex
	modelMetadataRegistry        map[string]modelsDevProvider
	modelMetadataRegistryAt      time.Time
	pluginManager                *PluginManager
	openaiGatewayService         *OpenAIGatewayService
	agentIdentityTaskMu          sync.Mutex
	agentIdentityWS              agentIdentityWSConnectionInvalidator
	// grokWSDialer is optional; realtime account tests use the default OpenAI-style
	// WS dialer when nil (supports proxy + coder/websocket handshake).
	grokWSDialer openAIWSClientDialer
}

func (s *AccountTestService) SetSettingService(settingService *SettingService) {
	if s != nil {
		s.settingService = settingService
	}
}

func (s *AccountTestService) SetPluginManager(pluginManager *PluginManager) {
	if s != nil {
		s.pluginManager = pluginManager
	}
}

func (s *AccountTestService) SetOpenAIGatewayService(gateway *OpenAIGatewayService) {
	if s != nil {
		s.openaiGatewayService = gateway
	}
}

// FetchOpenAIAccountModels uses the shared cached discovery path for the test picker.
// It only fills picker-only gaps (local display-name fallbacks, OAuth image choices)
// on its own copy; the shared catalog and its cache stay untouched.
func (s *AccountTestService) FetchOpenAIAccountModels(ctx context.Context, account *Account) ([]openai.Model, error) {
	if s != nil && account.IsOpenAISiwc() {
		ids, err := ResolveSIWCModelIDs(ctx, s.siwcModelRepo(), s.siwcModelSettings(), account)
		if err != nil {
			return nil, err
		}
		models := make([]openai.Model, 0, len(ids))
		for _, id := range ids {
			models = append(models, openai.Model{ID: id, Type: "model", DisplayName: id})
		}
		return models, nil
	}
	if account != nil && account.IsBasispointsExcelShadow() {
		ids := s.excelLocalModelInventory(ctx, account)
		models := make([]openai.Model, 0, len(ids))
		for _, id := range ids {
			models = append(models, openai.Model{ID: id, Type: "model", DisplayName: id})
		}
		return models, nil
	}
	if s == nil || s.openaiGatewayService == nil {
		return nil, errors.New("OpenAI model discovery service is unavailable")
	}
	response, err := s.openaiGatewayService.FetchOpenAIModelsList(ctx, account)
	if err != nil {
		return nil, err
	}
	// The shared discovery response is the raw upstream catalog. Project it
	// through the account mapping before exposing it in the admin picker so
	// configured aliases remain public names and unconfigured models stay out.
	projectedBody, err := projectAccountModelsBody(response.Body, account, nil, false)
	if err != nil {
		return nil, fmt.Errorf("project OpenAI account models: %w", err)
	}
	var payload struct {
		Data []openai.Model `json:"data"`
	}
	if err := json.Unmarshal(projectedBody, &payload); err != nil {
		return nil, fmt.Errorf("decode OpenAI account models: %w", err)
	}
	// Every entry in the picker is labelled by the same rule: the upstream display
	// name when the catalog has one, otherwise the local catalog name for that model
	// ID, otherwise the raw ID. Without this the picker mixes "GPT-5.6 Sol" with
	// "gpt-5.6-sol" for the same catalog.
	for i := range payload.Data {
		model := &payload.Data[i]
		if strings.TrimSpace(model.DisplayName) == "" {
			model.DisplayName = openaiCodexDisplayName(model.ID)
		}
		if strings.TrimSpace(model.Type) == "" {
			model.Type = "model"
		}
	}
	// Codex discovery lists Responses drivers, not image_generation tool models.
	// Add locally supported image choices only to the OAuth test picker; keep the
	// shared upstream catalog and API-key discovery authoritative.
	if account != nil && account.IsOpenAIOAuthLike() {
		passthrough := account.IsOpenAIPassthroughEnabled()
		seen := make(map[string]bool, len(payload.Data))
		for _, model := range payload.Data {
			seen[model.ID] = true
		}
		for _, model := range openai.DefaultModels {
			if IsGPTImageGenerationModel(model.ID) && account.IsModelSupported(model.ID) && !seen[model.ID] {
				if !passthrough && !IsGPTImageGenerationModel(account.GetMappedModel(model.ID)) {
					continue
				}
				payload.Data = append(payload.Data, model)
				seen[model.ID] = true
			}
		}
		// Image models that a configured alias points at are absent from the Codex
		// manifest, so the projection alone cannot surface them. Resolve each public
		// name to its target and keep the entry when that target is an image model.
		// Judging by the target rather than the public name keeps a lookalike name
		// (for example an alias spelled "gpt-image-*" that maps to a text model)
		// from being synthesized into the picker.
		// Passthrough keeps native image names without applying mapping targets.
		for publicID := range account.GetModelMapping() {
			if strings.Contains(publicID, "*") || seen[publicID] {
				continue
			}
			target := publicID
			if !passthrough {
				target = account.GetMappedModel(publicID)
			}
			if !IsGPTImageGenerationModel(target) {
				continue
			}
			payload.Data = append(payload.Data, openai.Model{ID: publicID, Object: "model", Type: "model", OwnedBy: "openai", DisplayName: openaiCodexDisplayName(publicID)})
			seen[publicID] = true
		}
	}
	return payload.Data, nil
}

// NewAccountTestService creates a new AccountTestService.
// The trailing dependencies remain variadic to keep older tests/build wiring source-compatible while
// still accepting the full dependency list used by production wiring, including the Kiro gateway.
func NewAccountTestService(
	accountRepo AccountRepository,
	geminiTokenProvider *GeminiTokenProvider,
	claudeTokenProvider *ClaudeTokenProvider,
	grokTokenProvider *GrokTokenProvider,
	antigravityGatewayService *AntigravityGatewayService,
	args ...any,
) *AccountTestService {
	var kiroGatewayService *KiroGatewayService
	var rateLimitService *RateLimitService
	var httpUpstream HTTPUpstream
	var openAITokenProvider *OpenAITokenProvider
	var cfg *config.Config
	var tlsFPProfileService *TLSFingerprintProfileService
	var settingService *SettingService
	var proxyResolver *ProxyResolver

	for _, arg := range args {
		switch value := arg.(type) {
		case *KiroGatewayService:
			kiroGatewayService = value
		case *RateLimitService:
			rateLimitService = value
		case HTTPUpstream:
			httpUpstream = value
		case *OpenAITokenProvider:
			openAITokenProvider = value
		case *config.Config:
			cfg = value
		case *TLSFingerprintProfileService:
			tlsFPProfileService = value
		case *SettingService:
			settingService = value
		case *ProxyResolver:
			proxyResolver = value
		}
	}
	return &AccountTestService{
		accountRepo:               accountRepo,
		geminiTokenProvider:       geminiTokenProvider,
		claudeTokenProvider:       claudeTokenProvider,
		grokTokenProvider:         grokTokenProvider,
		antigravityGatewayService: antigravityGatewayService,
		kiroGatewayService:        kiroGatewayService,
		rateLimitService:          rateLimitService,
		httpUpstream:              httpUpstream,
		openAITokenProvider:       openAITokenProvider,
		proxyResolver:             proxyResolver,
		cfg:                       cfg,
		tlsFPProfileService:       tlsFPProfileService,
		settingService:            settingService,
	}
}

//nolint:unused // 预留给后续测试链路复用，先保持本提交最小差异
func (s *AccountTestService) handleOpenAITestFailure(ctx context.Context, account *Account, statusCode int, headers http.Header, responseBody []byte) {
	if account == nil {
		return
	}

	if s.rateLimitService != nil {
		s.rateLimitService.HandleUpstreamError(ctx, account, statusCode, headers, responseBody)
		if statusCode == http.StatusTooManyRequests {
			if resetAt := s.rateLimitService.calculateOpenAI429ResetTime(headers); resetAt != nil {
				account.RateLimitResetAt = resetAt
			}
		}
		return
	}

	if statusCode == http.StatusTooManyRequests && s.accountRepo != nil {
		if resetAt := (&RateLimitService{}).calculateOpenAI429ResetTime(headers); resetAt != nil {
			_ = s.accountRepo.SetRateLimited(ctx, account.ID, *resetAt)
			account.RateLimitResetAt = resetAt
		}
	}
}

func (s *AccountTestService) TouchLastUsed(ctx context.Context, accountID int64) error {
	if s == nil || s.accountRepo == nil || accountID <= 0 {
		return nil
	}
	return s.accountRepo.UpdateLastUsed(ctx, accountID)
}

func (s *AccountTestService) validateUpstreamBaseURL(raw string) (string, error) {
	if s.cfg == nil {
		return "", errors.New("config is not available")
	}
	if !s.cfg.Security.URLAllowlist.Enabled {
		return urlvalidator.ValidateURLFormat(raw, s.cfg.Security.URLAllowlist.AllowInsecureHTTP)
	}
	normalized, err := urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{
		AllowedHosts:     s.cfg.Security.URLAllowlist.UpstreamHosts,
		RequireAllowlist: true,
		AllowPrivate:     s.cfg.Security.URLAllowlist.AllowPrivateHosts,
	})
	if err != nil {
		return "", err
	}
	return normalized, nil
}

// generateSessionString generates a Claude Code style session string.
// The output format is determined by the UA version in claude.DefaultHeaders(),
// ensuring consistency between the user_id format and the UA sent to upstream.
func generateSessionString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	hex64 := hex.EncodeToString(b)
	sessionUUID := uuid.New().String()
	uaVersion := ExtractCLIVersion(claude.DefaultHeaders()["User-Agent"])
	return FormatMetadataUserID(hex64, "", sessionUUID, uaVersion), nil
}

// createTestPayload creates a Claude Code style test request payload
func createTestPayload(modelID string, opts ...AccountTestOptions) (map[string]any, error) {
	input, err := accountTestTextInputFromOptions(opts...)
	if err != nil {
		return nil, err
	}
	content := input.AnthropicContent("hi")
	content[len(content)-1]["cache_control"] = map[string]string{"type": "ephemeral"}
	sessionID, err := generateSessionString()
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"model": modelID,
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": content,
			},
		},
		"system": []map[string]any{
			{
				"type": "text",
				"text": claudeCodeSystemPrompt,
				"cache_control": map[string]string{
					"type": "ephemeral",
				},
			},
		},
		"metadata": map[string]string{
			"user_id": sessionID,
		},
		"max_tokens": accountTestOutputTokens(firstAccountTestOptions(opts), 1024),
		"stream":     true,
	}
	if !claude.RejectsTemperature(modelID) {
		payload["temperature"] = 1
	}
	return payload, nil
}

// TestAccountConnection tests an account's connection by sending a test request
// All account types use full Claude Code client characteristics, only auth header differs
// modelID is optional - if empty, defaults to claude.DefaultTestModel
// mode is optional - "compact" routes OpenAI accounts to the /responses/compact probe path
// opts is optional media (image/audio data URLs for real generation / STT).
func (s *AccountTestService) TestAccountConnection(c *gin.Context, accountID int64, modelID string, prompt string, mode string, opts ...AccountTestOptions) (resultErr error) {
	initAccountTestLogger(c, accountID, modelID, mode)
	s.initAccountTestDiagnostics(c)
	audit := &accountTestModelAudit{requested: strings.TrimSpace(modelID)}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), accountTestModelAuditKey{}, audit))
	ctx := c.Request.Context()
	testOpts := firstAccountTestOptions(opts)

	// Internal text probes retain the account snapshot accepted for their round.
	account := testOpts.accountSnapshot
	if account == nil {
		var err error
		account, err = s.accountRepo.GetByID(ctx, accountID)
		if err != nil || account == nil {
			return s.sendErrorAndEnd(c, "Account not found")
		}
	}
	audit.platform = account.Platform
	bindAccountTestPlatform(c, account)
	if testOpts.hasGeminiImageOptions() && ((!account.IsGemini() && account.Platform != PlatformAntigravity) || account.IsBasispointsExcelShadow()) {
		return s.sendErrorAndEnd(c, "Gemini image options require a Gemini or Antigravity account")
	}
	if err := testOpts.validateImageOutputOptionsForAccount(account); err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if isOpenAIImageAnimatedOrVectorFormat(testOpts.OutputFormat) && (!account.IsOpenAI() || account.IsBasispointsExcelShadow()) {
		return s.sendErrorAndEnd(c, "GIF/SVG output requires the native Images endpoint on an OpenAI account")
	}

	// Validate attachment budgets and content before any provider can send a request.
	input, err := prepareAccountTestTextInput(prompt, testOpts)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	testOpts.textInput = input
	rememberAccountTestAttachmentInput(c, input)
	opts = []AccountTestOptions{testOpts}
	if len(input.Images) > 0 || len(testOpts.TextFiles) > 0 {
		if account.IsTypeSafe() {
			return s.sendErrorAndEnd(c, "TypeSafe state tests do not support attachments")
		}
		if normalizeAccountTestMode(mode) == AccountTestModeCompact {
			return s.sendErrorAndEnd(c, "Compact capability tests do not support attachments")
		}
	}

	// Excel must resolve shared configuration before inspecting any stored Extra.
	if account.IsBasispointsExcelShadow() {
		return s.testExcelAccountConnection(c, account, modelID, prompt, normalizeAccountTestMode(mode), opts...)
	}

	// Synthetic UI load-test accounts exercise the real SSE parsing and modal
	// interactions, but intentionally do not send their placeholder credentials
	// to an upstream provider.
	if account.IsSyntheticUITest() {
		if len(input.Images) > 0 || len(input.TextFiles) > 0 {
			return s.sendErrorAndEnd(c, "Synthetic account tests do not support attachments")
		}
		testModelID := modelID
		if testModelID == "" {
			testModelID = claude.DefaultTestModel
		}
		s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})
		s.sendEvent(c, TestEvent{Type: "content", Text: "Synthetic Anthropic OAuth account is healthy and interactive."})
		s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
		return nil
	}

	// Route to platform-specific test method
	// 按入站协议分流的多协议供应商（国产厂商等）：按账号协议选测试路径。
	if account.RoutesProtocolByInbound() {
		switch account.GetAPIProtocol() {
		case APIProtocolAdaptive:
			return s.testCNProviderAdaptiveConnection(c, account, modelID, prompt, testOpts)
		case APIProtocolResponses:
			return s.testOpenAIAccountConnection(c, account, modelID, prompt, normalizeAccountTestMode(mode), testOpts)
		case APIProtocolChatCompletions:
			return s.testCNProviderChatCompletionsConnection(c, account, modelID, prompt, testOpts)
		case APIProtocolAnthropic:
			return s.testCNProviderAnthropicConnection(c, account, modelID, testOpts)
		}
	}

	if account.IsOpenAI() {
		return s.testOpenAIAccountConnection(c, account, modelID, prompt, normalizeAccountTestMode(mode), testOpts)
	}

	if account.IsGemini() {
		return s.testGeminiAccountConnection(c, account, modelID, prompt, opts...)
	}

	if account.Platform == PlatformGrok {
		return s.testGrokAccountConnection(c, account, modelID, prompt, mode, testOpts)
	}

	if account.Platform == PlatformAntigravity {
		return s.routeAntigravityTest(c, account, modelID, prompt, opts...)
	}

	// 按模型分流的多模型聚合平台（OpenCode、Command Code 等）。
	if account.routesByModel() {
		return s.testModelRoutedAccountConnection(c, account, modelID, prompt, testOpts)
	}

	if account.IsTypeSafe() {
		return s.testTypeSafeAccountConnection(c, account, prompt)
	}

	if account.Platform == PlatformKiro {
		return s.testKiroAccountConnection(c, account, modelID, testOpts)
	}

	return s.testClaudeAccountConnection(c, account, modelID, opts...)
}

// testModelRoutedAccountConnection probes the native endpoint for the selected
// model on providers that route by model (see ProviderRoutingByModel). Adaptive
// accounts (the default) follow the provider's protocol rules, e.g. OpenCode Go:
// grok/gpt/muse-spark → Responses, minimax/qwen → Anthropic, everything else
// (including deepseek-v4-flash) → Chat Completions. A pinned api_protocol
// overrides that catalog. Falling through to the generic Claude tester used
// credentials.base_url + /v1/messages?beta=true, which 404s as HTML on
// https://opencode.ai/zen/go/v1/v1/messages.
func (s *AccountTestService) testModelRoutedAccountConnection(c *gin.Context, account *Account, modelID string, prompt string, opts ...AccountTestOptions) error {
	options := firstAccountTestOptions(opts)
	input, err := prepareAccountTestTextInput(prompt, options)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	options.textInput = input
	testModelID := strings.TrimSpace(modelID)
	if testModelID == "" {
		testModelID = account.providerDefaultTestModel()
	}
	if testModelID == "" {
		testModelID = openai.DefaultTestModel
	}
	testModelID = account.GetMappedModel(testModelID)
	if account.IsOpenCodeGo() && IsOpenCodeUnsupportedModel(testModelID) {
		return fmt.Errorf("model %q is not supported on OpenCode standard gateway (gemini models require Google SDK endpoint, jev models require System One endpoint)", testModelID)
	}
	// 与网关同一判定（含上游模型目录）；测试没有入站协议，取模型的首选协议。
	protocol := account.resolveModelRoutedProtocol(testModelID)
	if s.openaiGatewayService != nil {
		protocol = s.openaiGatewayService.resolveUpstreamProtocolFor(c.Request.Context(), account, "", testModelID)
	}
	switch protocol {
	case APIProtocolAnthropic:
		return s.testCNProviderAnthropicConnection(c, account, testModelID, options)
	case APIProtocolResponses:
		return s.testModelRoutedResponsesConnection(c, account, testModelID, options)
	default:
		return s.testCNProviderChatCompletionsConnection(c, account, testModelID, prompt, options)
	}
}

func (s *AccountTestService) testModelRoutedResponsesConnection(c *gin.Context, account *Account, testModelID string, opts ...AccountTestOptions) error {
	authToken := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if authToken == "" {
		return s.sendErrorAndEnd(c, "No API key available")
	}
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()
	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})
	return s.testCNProviderAdaptiveResponsesConnection(c, account, testModelID, authToken, opts...)
}

func (s *AccountTestService) testCNProviderChatCompletionsConnection(c *gin.Context, account *Account, modelID string, prompt string, opts ...AccountTestOptions) error {
	testModelID := strings.TrimSpace(modelID)
	if testModelID == "" {
		testModelID = account.providerDefaultTestModel()
	}
	if testModelID == "" {
		testModelID = openai.DefaultTestModel
	}
	testModelID = account.GetMappedModel(testModelID)

	authToken := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if authToken == "" {
		return s.sendErrorAndEnd(c, "No API key available")
	}

	baseURL := account.GetOpenAIBaseURL()
	normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid base URL: %s", err.Error()))
	}

	return s.testOpenAIChatCompletionsConnection(c, account, testModelID, prompt, normalizedBaseURL, authToken, opts...)
}

// testKiroAccountConnection tests a Kiro account by reusing the Kiro gateway protocol conversion.
func (s *AccountTestService) testKiroAccountConnection(c *gin.Context, account *Account, modelID string, opts ...AccountTestOptions) error {
	input, err := accountTestTextInputFromOptions(opts...)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	ctx := c.Request.Context()
	testModelID := strings.TrimSpace(modelID)
	if testModelID == "" {
		testModelID = s.defaultKiroTestModel(ctx, account)
		if testModelID == "" {
			return s.sendErrorAndEnd(c, "Kiro account has no supported test model")
		}
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})

	request, body, err := buildAccountTestKiroRequest(testModelID, input, firstAccountTestOptions(opts))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create test payload")
	}

	gateway := s.kiroGatewayService
	if gateway == nil {
		return s.sendErrorAndEnd(c, "Kiro gateway service not configured")
	}
	recorder := httptest.NewRecorder()
	gatewayCtx, _ := gin.CreateTestContext(recorder)
	gatewayCtx.Request = c.Request.Clone(ctx)

	if _, err := gateway.ForwardAnthropic(ctx, gatewayCtx, account, body, request, false); err != nil {
		if len(input.Images) > 0 || len(input.TextFiles) > 0 {
			return s.sendErrorAndEnd(c, "request_failed")
		}
		message := extractClaudeErrorMessage(recorder.Body.Bytes())
		if message == "" {
			message = err.Error()
		}
		return s.sendErrorAndEnd(c, message)
	}

	text, err := extractClaudeMessageText(recorder.Body.Bytes())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to parse response: %s", err.Error()))
	}
	if text == "" {
		text = "(empty response)"
	}

	s.sendEvent(c, TestEvent{Type: "content", Text: text})
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func (s *AccountTestService) defaultKiroTestModel(ctx context.Context, account *Account) string {
	settings := s.settingService
	if settings == nil && s.kiroGatewayService != nil {
		settings = s.kiroGatewayService.settingService
	}
	ids := AccountAvailableModelIDs(ctx, settings, account)
	for _, id := range ids {
		if id == "auto" {
			return id
		}
	}
	for _, id := range ids {
		if !strings.Contains(id, "*") {
			return id
		}
	}
	return ""
}

func buildAccountTestKiroRequest(model string, input *accountTestTextInput, opts ...AccountTestOptions) (kiro.AnthropicRequest, []byte, error) {
	content, err := json.Marshal(input.AnthropicContent("hi"))
	if err != nil {
		return kiro.AnthropicRequest{}, nil, err
	}
	request := kiro.AnthropicRequest{
		Model: model, Messages: []kiro.AnthropicMessage{{Role: "user", Content: content}}, MaxTokens: accountTestOutputTokens(firstAccountTestOptions(opts), 256),
	}
	body, err := json.Marshal(map[string]any{
		"model": model, "messages": request.Messages, "max_tokens": request.MaxTokens, "stream": false,
	})
	return request, body, err
}

func extractClaudeMessageText(body []byte) (string, error) {
	var payload struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(payload.Content))
	for _, block := range payload.Content {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, ""), nil
}

func extractClaudeErrorMessage(body []byte) string {
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Error.Message)
}

// testClaudeAccountConnection tests an Anthropic Claude account's connection
func (s *AccountTestService) testClaudeAccountConnection(c *gin.Context, account *Account, modelID string, opts ...AccountTestOptions) error {
	ctx := c.Request.Context()

	// Determine the model to use
	testModelID := modelID
	if testModelID == "" {
		testModelID = claude.DefaultTestModel
	}

	// API Key 账号测试连接时也需要应用通配符模型映射。
	if account.Type == "apikey" {
		testModelID = account.GetMappedModel(testModelID)
	}

	// Bedrock accounts use a separate test path
	if account.IsBedrock() {
		return s.testBedrockAccountConnection(c, ctx, account, testModelID, opts...)
	}
	if account.Type == AccountTypeServiceAccount {
		return s.testClaudeVertexServiceAccountConnection(c, ctx, account, testModelID, opts...)
	}

	// Determine authentication method and API URL
	var authToken string
	var apiURL string

	if account.IsOAuth() {
		apiURL = testClaudeAPIURL
		authToken = account.GetCredential("access_token")
		if authToken == "" {
			return s.sendErrorAndEnd(c, "No access token available")
		}
	} else if account.Type == "apikey" {
		authToken = account.GetCredential("api_key")
		if authToken == "" {
			return s.sendErrorAndEnd(c, "No API key available")
		}

		baseURL := account.GetBaseURL()
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid base URL: %s", err.Error()))
		}
		apiURL = buildAnthropicMessagesURL(normalizedBaseURL)
	} else {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Unsupported account type: %s", account.Type))
	}

	// Set SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// Create Claude Code style payload (same for all account types)
	payload, err := createTestPayload(testModelID, opts...)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create test payload")
	}
	payloadBytes, _ := json.Marshal(payload)

	// Send test_start event
	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}

	// Set common headers
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")

	// Apply Claude Code client headers
	for key, value := range claude.DefaultHeaders() {
		req.Header.Set(key, value)
	}

	// Set authentication header
	if account.IsOAuth() {
		req.Header.Set("anthropic-beta", claude.DefaultBetaHeader)
		req.Header.Set("Authorization", "Bearer "+authToken)
	} else {
		req.Header.Set("anthropic-beta", claude.APIKeyBetaHeader)
		// Ollama Cloud Anthropic 兼容端点按实际 base_url 强制 Bearer，
		// 其余保持 extra/default 行为。
		setAnthropicAPIKeyAuthHeader(req.Header, account, authToken, account.GetBaseURL())
	}

	// 账号级请求头覆写：测试请求与真实转发保持一致的最终头
	account.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(payloadBytes))

	// Get proxy URL
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	resp, err := s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		errMsg := fmt.Sprintf("API returned %d: %s", resp.StatusCode, string(body))

		// 403 表示账号被上游封禁，标记为 error 状态
		if resp.StatusCode == http.StatusForbidden {
			_ = s.accountRepo.SetError(ctx, account.ID, accountTestStoredError(c, errMsg))
		}

		return s.sendErrorAndEnd(c, errMsg)
	}

	// Process SSE stream
	return s.processClaudeStream(c, resp.Body)
}

func (s *AccountTestService) testClaudeVertexServiceAccountConnection(c *gin.Context, ctx context.Context, account *Account, testModelID string, opts ...AccountTestOptions) error {
	if mappedModel, matched := account.ResolveMappedModel(testModelID); matched {
		testModelID = mappedModel
	} else {
		testModelID = normalizeVertexAnthropicModelID(claude.NormalizeModelID(testModelID))
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	payload, err := createTestPayload(testModelID, opts...)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create test payload")
	}
	payloadBytes, _ := json.Marshal(payload)
	vertexBody, err := buildVertexAnthropicRequestBody(payloadBytes)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to create Vertex request body: %s", err.Error()))
	}

	if s.claudeTokenProvider == nil {
		return s.sendErrorAndEnd(c, "Claude token provider not configured")
	}
	accessToken, err := s.claudeTokenProvider.GetAccessToken(ctx, account)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to get service account access token: %s", err.Error()))
	}

	fullURL, err := buildVertexAnthropicURL(account.VertexProjectID(), account.VertexLocation(testModelID), testModelID, true)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to build Vertex URL: %s", err.Error()))
	}

	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(vertexBody))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)

	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	resp, err := s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		errMsg := fmt.Sprintf("API returned %d: %s", resp.StatusCode, string(body))
		if resp.StatusCode == http.StatusForbidden {
			_ = s.accountRepo.SetError(ctx, account.ID, accountTestStoredError(c, errMsg))
		}
		return s.sendErrorAndEnd(c, errMsg)
	}

	return s.processClaudeStream(c, resp.Body)
}

func buildBedrockTestPayload(modelID string) map[string]any {
	payload := map[string]any{
		"anthropic_version": "bedrock-2023-05-31",
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{
						"type": "text",
						"text": "hi",
					},
				},
			},
		},
		"max_tokens": 256,
	}
	if !claude.RejectsTemperature(modelID) {
		payload["temperature"] = 1
	}
	return payload
}

// testBedrockAccountConnection tests a Bedrock (SigV4 or API Key) account using non-streaming invoke
func (s *AccountTestService) testBedrockAccountConnection(c *gin.Context, ctx context.Context, account *Account, testModelID string, opts ...AccountTestOptions) error {
	input, err := accountTestTextInputFromOptions(opts...)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	region := bedrockRuntimeRegion(account)
	resolvedModelID, ok := ResolveBedrockModelID(account, testModelID)
	if !ok {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Unsupported Bedrock model: %s", testModelID))
	}
	testModelID = resolvedModelID

	// Set SSE headers (test UI expects SSE)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// Create a minimal Bedrock-compatible payload (no stream, no cache_control)
	bedrockPayload := buildBedrockTestPayload(testModelID)
	bedrockPayload["messages"] = []map[string]any{
		{
			"role":    "user",
			"content": input.AnthropicContent("hi"),
		},
	}
	bedrockPayload["max_tokens"] = accountTestOutputTokens(firstAccountTestOptions(opts), 256)
	bedrockBody, _ := json.Marshal(bedrockPayload)

	// Use non-streaming endpoint (response is standard Claude JSON)
	apiURL := BuildBedrockURL(region, testModelID, false)

	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(bedrockBody))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")

	// Sign or set auth based on account type
	if account.IsBedrockAPIKey() {
		apiKey := account.GetCredential("api_key")
		if apiKey == "" {
			return s.sendErrorAndEnd(c, "No API key available")
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
	} else {
		signer, err := NewBedrockSignerFromAccount(account)
		if err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to create Bedrock signer: %s", err.Error()))
		}
		if err := signer.SignRequest(ctx, req, bedrockBody); err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to sign request: %s", err.Error()))
		}
	}

	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	resp, err := s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, nil)
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := readAccountTestResponseBody(c, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return s.sendErrorAndEnd(c, fmt.Sprintf("API returned %d: %s", resp.StatusCode, string(body)))
	}

	// Bedrock non-streaming response is standard Claude JSON, extract the text
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to parse response: %s", err.Error()))
	}

	text := ""
	if len(result.Content) > 0 {
		text = result.Content[0].Text
	}
	if text == "" {
		text = "(empty response)"
	}

	s.sendEvent(c, TestEvent{Type: "content", Text: text})
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

// testOpenAIAccountConnection tests an OpenAI account's connection
func (s *AccountTestService) testOpenAIAccountConnection(c *gin.Context, account *Account, modelID string, prompt string, mode string, opts ...AccountTestOptions) error {
	options := firstAccountTestOptions(opts)
	mode = normalizeAccountTestMode(mode)
	if account.IsOpenAISiwc() {
		return s.testOpenAISiwcAccountConnection(c, account, modelID, prompt, mode, options)
	}
	if mode == AccountTestModeCompact && (isOpenAIImageAnimatedOrVectorFormat(options.OutputFormat) || options.FrameCount != nil || options.FrameDurationMS != nil || options.SVG != nil) {
		return s.sendErrorAndEnd(c, "GIF/SVG options require an image test using the native Images endpoint")
	}
	if account.IsBasispointsExcelShadow() && isOpenAIImageAnimatedOrVectorFormat(options.OutputFormat) {
		return s.sendErrorAndEnd(c, "GIF/SVG output requires the native Images endpoint")
	}
	if account.IsBasispointsExcelShadow() {
		return s.testExcelAccountConnection(c, account, modelID, prompt, mode, opts...)
	}
	ctx := c.Request.Context()
	input, err := prepareAccountTestTextInput(prompt, options)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	options.textInput = input
	opts = []AccountTestOptions{options}
	if mode == AccountTestModeCompact && (len(input.Images) > 0 || len(options.TextFiles) > 0) {
		return s.sendErrorAndEnd(c, "Compact capability tests do not support attachments")
	}

	requestedModelID := strings.TrimSpace(modelID)
	if requestedModelID == "" {
		if strings.EqualFold(strings.TrimSpace(options.OutputFormat), "svg") && isOpenAIBackendImageRouteAccount(account) {
			return s.sendErrorAndEnd(c, "WebBackend SVG requires an explicit text model or auto")
		}
		if mode == AccountTestModeImage || mode == AccountTestModeImageResponses {
			requestedModelID = DefaultOpenAIImageGenerationModel
		} else {
			requestedModelID = openai.DefaultTestModel
		}
	}

	if mode == AccountTestModeImage || mode == AccountTestModeImageResponses {
		imagePrompt := strings.TrimSpace(prompt)
		if imagePrompt == "" {
			imagePrompt = defaultOpenAIImageTestPrompt
		}
		downstream := OpenAIImageProtocolImages
		if mode == AccountTestModeImageResponses {
			downstream = OpenAIImageProtocolResponses
		}
		return s.testOpenAIImageByDownstream(c, ctx, account, requestedModelID, imagePrompt, downstream, opts...)
	}

	// Ordinary compact/text probes keep the established account-level mapping.
	// Image probes pass the requested name into the formal image task and provide
	// the mapped image model separately, matching production image forwarding.
	testModelID := account.GetMappedModel(requestedModelID)
	if mode == AccountTestModeCompact {
		return s.testOpenAICompactConnection(c, account, testModelID)
	}

	// Route to image generation test if either the selected model or its account
	// mapping is image-capable. FireFly remains image-only with arbitrary names.
	if IsOpenAIFireFlyAccount(account) || isOpenAIImageModel(requestedModelID) || isOpenAIImageModel(testModelID) {
		imagePrompt := strings.TrimSpace(prompt)
		if imagePrompt == "" {
			imagePrompt = defaultOpenAIImageTestPrompt
		}
		downstream := OpenAIImageProtocolImages
		return s.testOpenAIImageByDownstream(c, ctx, account, requestedModelID, imagePrompt, downstream, opts...)
	}
	if isOpenAIImageAnimatedOrVectorFormat(options.OutputFormat) || options.FrameCount != nil || options.FrameDurationMS != nil || options.SVG != nil {
		return s.sendErrorAndEnd(c, "GIF/SVG options require an image test using the native Images endpoint")
	}

	credentialAccount := account
	if account.IsShadow() {
		resolved, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
		credentialAccount = resolved
	}

	// Determine authentication method and API URL
	var authToken string
	var apiURL string
	var isOAuth bool

	if credentialAccount.IsOAuth() {
		isOAuth = true
		// Agent Identity signs each request and does not retain the OAuth token.
		if !credentialAccount.IsOpenAIAgentIdentity() {
			authToken = credentialAccount.GetOpenAIAccessToken()
		}
		if authToken == "" && !credentialAccount.IsOpenAIAgentIdentity() {
			return s.sendErrorAndEnd(c, "No access token available")
		}

		// OAuth uses ChatGPT internal API
		apiURL = chatgptCodexAPIURL
	} else if credentialAccount.Type == "apikey" {
		// API Key - use Platform API
		authToken = credentialAccount.GetOpenAIProtocolAPIKey()
		if authToken == "" {
			return s.sendErrorAndEnd(c, "No API key available")
		}

		baseURL := credentialAccount.GetOpenAIBaseURL()
		if baseURL == "" {
			baseURL = "https://api.openai.com"
		}
		normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid base URL: %s", err.Error()))
		}
		if !openai_compat.ShouldUseResponsesAPI(account.Extra) {
			return s.testOpenAIChatCompletionsConnection(c, account, testModelID, prompt, normalizedBaseURL, authToken, opts...)
		}
		apiURL = buildOpenAIResponsesURLForPlatform(credentialAccount.Platform, normalizedBaseURL)
	} else {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Unsupported account type: %s", account.Type))
	}

	// Set SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// Create OpenAI Responses API payload. OAuth accounts use ChatGPT Codex
	// upstream and must apply the same model normalization as real forwarding.
	upstreamTestModelID := testModelID
	if isOAuth {
		upstreamTestModelID = normalizeOpenAIModelForUpstream(credentialAccount, testModelID)
	}
	payload := createOpenAITestPayload(upstreamTestModelID, isOAuth)
	payload["input"] = input.ResponsesInput("hi")
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to encode test payload: %s", err))
	}
	payloadBytes, err = s.settingService.migrateOpenAIResponsesInstructions(ctx, account, payloadBytes, upstreamTestModelID)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}

	// Send test_start event once. A task-invalid Agent Identity response may
	// restart this probe after registering a replacement task.
	if !agentIdentityTaskRecoveryWasTried(ctx) {
		s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})
	}

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))

	// Set common headers
	req.Header.Set("Content-Type", "application/json")
	if !isOAuth {
		applyOpenAICodexProbeHeaders(req.Header)
	}
	if credentialAccount.IsOpenAIAgentIdentity() {
		authHeaders, authErr := buildAgentIdentityAuthenticationHeaders(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, credentialAccount)
		if authErr != nil {
			return s.sendErrorAndEnd(c, "Failed to build Agent Identity authentication")
		}
		for key, values := range authHeaders {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}

	// Set OAuth-specific headers for ChatGPT internal API
	if isOAuth {
		req.Host = "chatgpt.com"
		req.Header.Set("accept", "text/event-stream")
		req.Header.Set("OpenAI-Beta", "responses=experimental")
		canonical := resolveCodexOutboundIdentity("")
		req.Header.Set("Originator", canonical.originator)
		if customUA := strings.TrimSpace(credentialAccount.GetOpenAIUserAgent()); customUA != "" {
			req.Header.Set("User-Agent", customUA)
		} else {
			req.Header.Set("User-Agent", canonical.userAgent)
		}
		setOpenAIChatGPTAccountHeaders(req.Header, credentialAccount)
		// 与真实转发一致：账号级自定义 UA 同样作为管理员显式配置传入，否则测试用的身份
		// 与该账号真实出站的身份不是同一个（issue #3901 的配对不变式由收口保证）。
		enforceCodexIdentityHeadersWithUA(req.Header, credentialAccount.GetOpenAIUserAgent())
	}

	// 账号级请求头覆写：测试请求与真实转发保持一致的最终头
	credentialAccount.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(payloadBytes))

	proxyURL, err := s.prepareOpenAIAccountTestRequest(req, account)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to prepare account test: %s", err.Error()))
	}

	rememberAccountTestSecrets(c, req, proxyURL)
	resp, err := s.doOpenAIAccountTestUpstream(req, proxyURL, account, true)
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if isOAuth && s.accountRepo != nil {
		if updates, err := extractOpenAICodexProbeUpdates(resp); err == nil && len(updates) > 0 {
			_ = s.accountRepo.UpdateExtra(ctx, account.ID, updates)
			if resetAt := extractCodexFiveHourResetAt(updates); resetAt != nil {
				_ = s.accountRepo.UpdateSessionWindowEnd(ctx, account.ID, *resetAt)
			}
			mergeAccountExtra(account, updates)
		}
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		body = redactAgentIdentitySensitiveBodyForAccount(ctx, s.accountRepo, credentialAccount, body)
		if !agentIdentityTaskRecoveryWasTried(ctx) && credentialAccount.IsOpenAIAgentIdentity() && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, body) {
			expectedTaskID := credentialAccount.GetCredential("task_id")
			if err := ensureAgentIdentityTaskForAccount(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, credentialAccount, expectedTaskID); err != nil {
				return s.sendErrorAndEnd(c, fmt.Sprintf("Agent Identity task recovery failed: %s", err.Error()))
			}
			c.Request = c.Request.WithContext(markAgentIdentityTaskRecoveryTried(ctx))
			return s.testOpenAIAccountConnection(c, account, modelID, prompt, mode, opts...)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			s.reconcileOpenAI429State(ctx, account, resp.Header, body)
		}
		// Persist only local diagnostics: upstream messages can echo credentials.
		upstreamCode := strings.TrimSpace(extractUpstreamErrorCode(body))
		if resp.StatusCode == http.StatusUnauthorized && credentialAccount.Platform == PlatformOpenAI {
			upstreamCode = extractOpenAIUsageProbeErrorCode(body)
		}
		var upstreamError struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &upstreamError)
		if s.accountRepo != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				switch upstreamCode {
				case "token_invalidated", "token_revoked":
					msg := "Token revoked (401): account authentication permanently revoked"
					_ = s.accountRepo.SetError(ctx, account.ID, msg)
				case "account_deactivated":
					msg := "Account deactivated (401): account has been deactivated"
					_ = s.accountRepo.SetError(ctx, account.ID, msg)
				default:
					if upstreamError.Detail == "Unauthorized" {
						msg := "Unauthorized (401): account authentication failed permanently"
						_ = s.accountRepo.SetError(ctx, account.ID, msg)
					} else if isOAuth {
						msg := "Authentication failed (401): invalid or expired credentials"
						cooldownMinutes := 10
						if s.cfg != nil && s.cfg.RateLimit.OAuth401CooldownMinutes > 0 {
							cooldownMinutes = s.cfg.RateLimit.OAuth401CooldownMinutes
						}
						until := time.Now().Add(time.Duration(cooldownMinutes) * time.Minute)
						_ = s.accountRepo.SetTempUnschedulable(ctx, account.ID, until, msg)
					} else {
						msg := "Authentication failed (401): invalid or expired credentials"
						_ = s.accountRepo.SetError(ctx, account.ID, msg)
					}
				}
			case http.StatusForbidden:
				msg := "Forbidden (403): account access denied"
				_ = s.accountRepo.SetError(ctx, account.ID, msg)
			}
		}
		return s.sendErrorAndEnd(c, accountTestHTTPError("API returned", resp.StatusCode, body))
	}

	if err := s.processOpenAIStream(c, resp.Body); err != nil {
		return err
	}
	return nil
}

// testGrokAccountConnection routes Grok admin connectivity tests by explicit mode first,
// then by selected model family for media. Standalone modes (search/tts/stt) never share
// the text Responses path; image/video never hit Responses either.
//
// Modes:
//   - default/text → Responses (optional model)
//   - image → /v1/images/generations (model optional; defaults to grok-imagine-image)
//   - video → /v1/videos/generations (model optional; defaults to grok-imagine-video)
//   - search → standalone web-search probe (gateway /v1/web_search semantics)
//   - tts → HTTP /v1/tts
//   - stt → HTTP /v1/stt (synthetic tiny wav probe)
//   - realtime → WS /v1/realtime dial + optional first server event
//
// When mode is default, image/video can still be inferred from model_id for backward compat.
func (s *AccountTestService) testGrokAccountConnection(c *gin.Context, account *Account, modelID, prompt, mode string, opts AccountTestOptions) error {
	ctx := c.Request.Context()
	input, attachmentErr := prepareAccountTestTextInput(prompt, opts)
	if attachmentErr != nil {
		return s.sendErrorAndEnd(c, attachmentErr.Error())
	}
	opts.textInput = input
	images := input.Images
	if len(images) > 1 {
		return s.sendErrorAndEnd(c, "Grok accepts at most one reference image")
	}
	opts.ImageDataURL = ""
	if len(images) == 1 {
		opts.ImageDataURL = images[0]
	}

	// Realtime is WebSocket-only and does not need HTTP upstream.
	mode = normalizeGrokAccountTestMode(mode)
	if (len(input.Images) > 0 || len(input.TextFiles) > 0) && (mode == AccountTestModeGrokSearch || mode == AccountTestModeGrokTTS || mode == AccountTestModeGrokSTT || mode == AccountTestModeGrokRealtime) {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok %s tests do not support image or text attachments", mode))
	}
	if mode == AccountTestModeDefault && len(input.TextFiles) > 0 && !isGrokImageGenerationModel(modelID) && !isGrokVideoGenerationModel(modelID) {
		mapped := account.GetMappedModel(strings.TrimSpace(modelID))
		if isGrokImageGenerationModel(mapped) || isGrokVideoGenerationModel(mapped) {
			return s.sendErrorAndEnd(c, "The mapped Grok media test does not support text attachments")
		}
	}
	if mode != AccountTestModeGrokRealtime && s.httpUpstream == nil {
		return s.sendErrorAndEnd(c, "HTTP upstream not configured")
	}

	authToken, err := s.grokTestAccessToken(ctx, account)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}

	// Explicit standalone / media modes always win over model id.
	switch mode {
	case AccountTestModeGrokSearch:
		return s.testGrokWebSearch(c, ctx, account, authToken, prompt)
	case AccountTestModeGrokTTS:
		return s.testGrokTTS(c, ctx, account, authToken, prompt)
	case AccountTestModeGrokSTT:
		return s.testGrokSTT(c, ctx, account, authToken, opts.AudioDataURL)
	case AccountTestModeGrokRealtime:
		return s.testGrokRealtime(c, ctx, account, authToken, modelID)
	case AccountTestModeGrokImage:
		return s.testGrokImageGeneration(c, ctx, account, authToken, resolveGrokImageTestModel(account, modelID), resolveGrokImagePrompt(prompt), opts.ImageDataURL)
	case AccountTestModeGrokVideo:
		return s.testGrokVideoGeneration(c, ctx, account, authToken, resolveGrokVideoTestModel(account, modelID), resolveGrokVideoPrompt(prompt), opts)
	case AccountTestModeGrokText:
		// Force text Responses even if model_id looks like media.
		testModelID := strings.TrimSpace(modelID)
		if testModelID == "" {
			testModelID = grokDefaultResponsesModel
		}
		if mapped := strings.TrimSpace(account.GetMappedModel(testModelID)); mapped != "" {
			testModelID = mapped
		}
		return s.testGrokResponsesConnection(c, ctx, account, authToken, testModelID, opts)
	}

	// mode == default: infer from model family (legacy UI / API clients).
	testModelID := strings.TrimSpace(modelID)
	if testModelID == "" {
		testModelID = grokDefaultResponsesModel
	}
	if mapped := strings.TrimSpace(account.GetMappedModel(testModelID)); mapped != "" {
		testModelID = mapped
	}

	switch {
	case isGrokImageGenerationModel(testModelID):
		return s.testGrokImageGeneration(c, ctx, account, authToken, testModelID, resolveGrokImagePrompt(prompt), opts.ImageDataURL)
	case isGrokVideoGenerationModel(testModelID):
		return s.testGrokVideoGeneration(c, ctx, account, authToken, testModelID, resolveGrokVideoPrompt(prompt), opts)
	default:
		return s.testGrokResponsesConnection(c, ctx, account, authToken, testModelID, opts)
	}
}

func resolveGrokImagePrompt(prompt string) string {
	if strings.TrimSpace(prompt) == "" {
		return defaultGrokImageTestPrompt
	}
	return strings.TrimSpace(prompt)
}

func resolveGrokVideoPrompt(prompt string) string {
	if strings.TrimSpace(prompt) == "" {
		return defaultGrokVideoTestPrompt
	}
	return strings.TrimSpace(prompt)
}

func resolveGrokImageTestModel(account *Account, modelID string) string {
	testModelID := strings.TrimSpace(modelID)
	if testModelID == "" {
		testModelID = "grok-imagine-image"
	}
	if mapped := strings.TrimSpace(account.GetMappedModel(testModelID)); mapped != "" {
		return mapped
	}
	return testModelID
}

func resolveGrokVideoTestModel(account *Account, modelID string) string {
	testModelID := strings.TrimSpace(modelID)
	if testModelID == "" {
		testModelID = "grok-imagine-video"
	}
	if mapped := strings.TrimSpace(account.GetMappedModel(testModelID)); mapped != "" {
		return mapped
	}
	return testModelID
}

func (s *AccountTestService) grokTestAccessToken(ctx context.Context, account *Account) (string, error) {
	switch account.Type {
	case AccountTypeOAuth:
		if s.grokTokenProvider == nil {
			return "", fmt.Errorf("grok token provider not configured")
		}
		// Manual tests skip production scheduling eligibility so paused/rate-limited
		// accounts can still be probed by admins (same as Codex/OpenAI tests).
		token, err := s.grokTokenProvider.GetAccessTokenForManualTest(ctx, account)
		if err != nil {
			return "", fmt.Errorf("failed to get grok access token: %s", err.Error())
		}
		return token, nil
	case AccountTypeAPIKey:
		authToken := strings.TrimSpace(account.GetCredential("api_key"))
		if authToken == "" {
			return "", fmt.Errorf("grok api key is missing")
		}
		return authToken, nil
	default:
		return "", fmt.Errorf("unsupported grok account type: %s", account.Type)
	}
}

func (s *AccountTestService) grokTestProxyURL(ctx context.Context, account *Account, targetURL string) (string, error) {
	return ResolveAccountProxyURL(ctx, s.proxyResolver, account, targetURL)
}

func (s *AccountTestService) prepareGrokTestSSE(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()
}

func (s *AccountTestService) applyGrokTestRequestHeaders(req *http.Request, account *Account, authToken string, accept string, models ...string) {
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("Authorization", "Bearer "+authToken)
	// Match gateway media/voice: CLI identity headers only on the CLI chat proxy.
	// api.x.ai media (images/videos) rejects or mistreats OAuth when CLI headers
	// are stamped on the official API host (e.g. ZDR upload_url false positives).
	if account.IsGrokOAuth() && req.URL != nil && isGrokCLIProxyTarget(req.URL.String()) {
		applyGrokCLIHeaders(req.Header)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header, models...)
}

func (s *AccountTestService) observeGrokTestResponse(ctx context.Context, account *Account, resp *http.Response) {
	if resp == nil {
		return
	}
	now := time.Now()
	// Error bodies carry Grok's free-usage, billing, and content-policy
	// classifications when quota headers are absent. Read only non-success
	// responses here, then restore the body because the caller still needs it
	// for the user-facing test result.
	var responseBody []byte
	if resp.StatusCode >= http.StatusBadRequest && resp.Body != nil {
		responseBody, _ = io.ReadAll(io.LimitReader(resp.Body, resolveUpstreamResponseReadLimit(s.cfg)+1))
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(responseBody))
	}
	snapshot := parseGrokQuotaSnapshot(resp.Header, resp.StatusCode, now)
	stampGrokQuotaSnapshotForPlan(account, snapshot, grokRequestedModelFromCtx(ctx))
	if snapshot != nil && s.accountRepo != nil {
		resetAt, limited := grokRateLimitResetAtForAccount(account, snapshot, now)
		if limited {
			normalizeGrokExhaustedWindowResets(snapshot, resetAt, now)
		}
		_ = s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{
			grokQuotaSnapshotExtraKey: snapshot,
		})
		if limited {
			persistGrokRateLimit(ctx, s.accountRepo, account, resetAt)
		} else if isSuccessfulGrokRateLimitRecovery(account, snapshot) {
			clearGrokRateLimitAfterRecovery(ctx, s.accountRepo, account)
		}
	} else if s.accountRepo != nil && isSuccessfulGrokRateLimitRecovery(account, &xai.QuotaSnapshot{StatusCode: resp.StatusCode}) {
		clearGrokRateLimitAfterRecovery(ctx, s.accountRepo, account)
	}
	if s.accountRepo == nil || len(responseBody) == 0 {
		if resp.StatusCode == http.StatusPaymentRequired && s.accountRepo != nil {
			stateCtx, cancel := openAIAccountStateContext(ctx)
			defer cancel()
			_ = s.accountRepo.SetTempUnschedulable(stateCtx, account.ID, now.Add(30*time.Minute), "grok payment required")
		}
		return
	}
	if isGrokContentPolicyRejection(resp.StatusCode, responseBody) {
		return
	}
	decision := classifyGrokUpstreamFailure(resp.StatusCode, responseBody, "")
	if decision.Class == GrokFailureFreeUsage {
		if resetAt, limited := grokRateLimitResetAtForAccount(account, snapshot, now); limited && resetAt.After(now) {
			persistGrokRateLimit(ctx, s.accountRepo, account, resetAt)
		} else {
			stateCtx, cancel := openAIAccountStateContext(ctx)
			_ = s.accountRepo.SetTempUnschedulable(stateCtx, account.ID, now.Add(grokFreeUsageProbeCooldown), "grok free usage exhausted")
			cancel()
		}
		return
	}
	if decision.Class == GrokFailureBilling && (isGrokSpendingLimitError(responseBody) || strings.Contains(strings.ToLower(decision.Reason), "credit")) {
		persistGrokRateLimit(ctx, s.accountRepo, account, grokSpendingLimitResetAt(account, now))
		return
	}
	cooldown := time.Duration(0)
	reason := ""
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		cooldown, reason = 10*time.Minute, "grok oauth token unauthorized"
	case http.StatusPaymentRequired:
		cooldown, reason = 30*time.Minute, "grok payment required"
	case http.StatusForbidden:
		cooldown, reason = 30*time.Minute, "grok entitlement or subscription tier denied"
	default:
		if resp.StatusCode >= 500 {
			cooldown, reason = 2*time.Minute, "grok upstream temporary error"
		}
	}
	if decision.Class == GrokFailureBilling && cooldown == 0 {
		cooldown, reason = 30*time.Minute, "grok payment required"
	}
	if cooldown > 0 {
		stateCtx, cancel := openAIAccountStateContext(ctx)
		defer cancel()
		until := now.Add(cooldown)
		if account.TempUnschedulableUntil != nil && account.TempUnschedulableUntil.After(until) {
			until = *account.TempUnschedulableUntil
		}
		_ = s.accountRepo.SetTempUnschedulable(
			stateCtx,
			account.ID,
			until,
			reason,
		)
	}
}

func (s *AccountTestService) testGrokResponsesConnection(c *gin.Context, ctx context.Context, account *Account, authToken, testModelID string, opts ...AccountTestOptions) error {
	input, err := accountTestTextInputFromOptions(opts...)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	apiURL, err := buildGrokResponsesURL(account, s.cfg, s.settingService)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok base URL: %s", err.Error()))
	}
	proxyURL, err := s.grokTestProxyURL(ctx, account, apiURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	s.prepareGrokTestSSE(c)

	// Connectivity input is independent from the shared quota probe contract.
	payloadBytes, err := json.Marshal(map[string]any{
		"model": testModelID, "input": input.ResponsesInput(grokQuotaProbeInput), "stream": true,
	})
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Grok test payload")
	}

	if !agentIdentityTaskRecoveryWasTried(ctx) {
		s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Grok request")
	}
	s.applyGrokTestRequestHeaders(req, account, authToken, "application/json, text/event-stream", headerOverrideBodyModel(payloadBytes))

	resp, err := s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Grok Responses API request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	s.observeGrokTestResponse(withGrokTeamRateLimitModel(ctx, testModelID), account, resp)

	if resp.StatusCode != http.StatusOK {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok Responses API returned %d: %s", resp.StatusCode, string(body)))
	}

	return s.processOpenAIStream(c, resp.Body)
}

func (s *AccountTestService) testGrokImageGeneration(c *gin.Context, ctx context.Context, account *Account, authToken, modelID, prompt, imageDataURL string) error {
	// With a source image, prefer /images/edits; otherwise /images/generations.
	endpoint := GrokMediaEndpointImagesGenerations
	imageDataURL = strings.TrimSpace(imageDataURL)
	hasSourceImage := imageDataURL != ""
	if hasSourceImage {
		endpoint = GrokMediaEndpointImagesEdits
	}

	// Align model aliases with gateway (e.g. grok-imagine → grok-imagine-image-quality).
	modelID = NormalizeGrokMediaModelForEndpoint(endpoint, modelID, hasSourceImage)
	if modelID == "" {
		modelID = "grok-imagine-image-quality"
	}

	apiURL, err := buildGrokMediaURL(account, s.cfg, endpoint, "")
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok media base URL: %s", err.Error()))
	}
	proxyURL, err := s.grokTestProxyURL(ctx, account, apiURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	s.prepareGrokTestSSE(c)
	s.sendEvent(c, TestEvent{Type: "test_start", Model: modelID})
	if endpoint == GrokMediaEndpointImagesEdits {
		s.sendEvent(c, TestEvent{Type: "status", Text: "Calling Grok /v1/images/edits with uploaded source image..."})
	} else {
		s.sendEvent(c, TestEvent{Type: "status", Text: "Calling Grok /v1/images/generations..."})
	}

	// Zero-data-retention teams reject URL format; always request base64 for admin tests.
	payload := map[string]any{
		"model":           modelID,
		"prompt":          prompt,
		"n":               1,
		"response_format": "b64_json",
	}
	if hasSourceImage {
		normalized, err := normalizeAccountTestImageDataURL(imageDataURL)
		if err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
		// Match gateway prepareGrokMediaForwardBody shape: {url, type:image_url}.
		payload["image"] = grokMediaImageObject(normalized)
		s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("source image ready (%d chars data URL)\n", len(normalized))})
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to marshal Grok image request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Grok image request")
	}
	s.applyGrokTestRequestHeaders(req, account, authToken, "application/json", headerOverrideBodyModel(payloadBytes))
	req.ContentLength = int64(len(payloadBytes))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(payloadBytes)), nil
	}

	// One retry on transport EOF (proxies occasionally drop large edit payloads).
	var resp *http.Response
	var doErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			s.sendEvent(c, TestEvent{Type: "status", Text: "Retrying Grok image request after transport error..."})
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
			if err != nil {
				return s.sendErrorAndEnd(c, "Failed to create Grok image retry request")
			}
			s.applyGrokTestRequestHeaders(req, account, authToken, "application/json", headerOverrideBodyModel(payloadBytes))
			req.ContentLength = int64(len(payloadBytes))
		}
		resp, doErr = s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
		if doErr == nil {
			break
		}
		if !isTransientGrokTransportError(doErr) || attempt == 1 {
			return s.sendErrorAndEnd(c, formatGrokImageTransportError(doErr, hasSourceImage, len(payloadBytes)))
		}
	}
	defer func() { _ = resp.Body.Close() }()
	s.observeGrokTestResponse(ctx, account, resp)

	body, err := readAccountTestResponseBody(c, resp.Body)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to read Grok image response: %s", err.Error()))
	}
	if resp.StatusCode != http.StatusOK {
		return s.sendErrorAndEnd(c, formatGrokImagesAPIError(resp.StatusCode, body, hasSourceImage))
	}

	var result struct {
		Data []struct {
			URL           string `json:"url"`
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
			MimeType      string `json:"mime_type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to parse Grok image response: %s", err.Error()))
	}
	if len(result.Data) == 0 {
		return s.sendErrorAndEnd(c, "No images returned from Grok API")
	}

	for _, item := range result.Data {
		if item.RevisedPrompt != "" {
			s.sendEvent(c, TestEvent{Type: "content", Text: item.RevisedPrompt})
		}
		mimeType := strings.TrimSpace(item.MimeType)
		if mimeType == "" {
			mimeType = "image/jpeg"
		}
		switch {
		case strings.TrimSpace(item.B64JSON) != "":
			s.sendEvent(c, TestEvent{
				Type:     "image",
				ImageURL: "data:" + mimeType + ";base64," + item.B64JSON,
				MimeType: mimeType,
			})
		case strings.TrimSpace(item.URL) != "":
			s.sendEvent(c, TestEvent{Type: "image", ImageURL: item.URL, MimeType: mimeType})
		}
	}
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func (s *AccountTestService) testGrokVideoGeneration(c *gin.Context, ctx context.Context, account *Account, authToken, modelID, prompt string, opts AccountTestOptions) error {
	apiURL, err := buildGrokMediaURL(account, s.cfg, GrokMediaEndpointVideosGenerations, "")
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok media base URL: %s", err.Error()))
	}
	proxyURL, err := s.grokTestProxyURL(ctx, account, apiURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	s.prepareGrokTestSSE(c)
	s.sendEvent(c, TestEvent{Type: "test_start", Model: modelID})
	s.sendEvent(c, TestEvent{Type: "status", Text: "Calling Grok /v1/videos/generations..."})

	payload := map[string]any{
		"model":        modelID,
		"prompt":       prompt,
		"duration":     6,
		"aspect_ratio": "16:9",
		"resolution":   "480p",
	}
	if img := strings.TrimSpace(opts.ImageDataURL); img != "" {
		normalized, err := normalizeAccountTestImageDataURL(img)
		if err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
		// First-frame / image-to-video input (xAI image field).
		payload["image"] = grokMediaImageObject(normalized)
		s.sendEvent(c, TestEvent{Type: "content", Text: "using uploaded first-frame / reference image\n"})
	}
	payloadBytes, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Grok video request")
	}
	s.applyGrokTestRequestHeaders(req, account, authToken, "application/json", headerOverrideBodyModel(payloadBytes))

	resp, err := s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	s.observeGrokTestResponse(ctx, account, resp)

	body, err := readAccountTestResponseBody(c, resp.Body)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to read Grok video response: %s", err.Error()))
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusCreated {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok videos API returned %d: %s", resp.StatusCode, string(body)))
	}

	requestID := strings.TrimSpace(gjson.GetBytes(body, "request_id").String())
	if requestID == "" {
		requestID = strings.TrimSpace(gjson.GetBytes(body, "id").String())
	}
	if requestID == "" {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video create response missing request_id: %s", string(body)))
	}

	s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("video request accepted: %s\n", requestID)})
	s.sendEvent(c, TestEvent{Type: "status", Text: "Polling video status until done (max ~60s)..."})

	statusURL, err := buildGrokMediaURL(account, s.cfg, GrokMediaEndpointVideoStatus, requestID)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok video status URL: %s", err.Error()))
	}

	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return s.sendErrorAndEnd(c, "Grok video poll canceled")
		}
		statusReq, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
		if err != nil {
			return s.sendErrorAndEnd(c, "Failed to create Grok video status request")
		}
		s.applyGrokTestRequestHeaders(statusReq, account, authToken, "application/json")
		statusResp, err := s.accountTestHTTPUpstream().Do(statusReq, proxyURL, account.ID, account.Concurrency)
		if err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video status failed: %s", err.Error()))
		}
		statusBody, _ := readAccountTestResponseBody(c, statusResp.Body)
		_ = statusResp.Body.Close()
		if statusResp.StatusCode != http.StatusOK && statusResp.StatusCode != http.StatusAccepted {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video status returned %d: %s", statusResp.StatusCode, string(statusBody)))
		}
		st := strings.ToLower(strings.TrimSpace(gjson.GetBytes(statusBody, "status").String()))
		progress := gjson.GetBytes(statusBody, "progress")
		if progress.Exists() {
			s.sendEvent(c, TestEvent{Type: "status", Text: fmt.Sprintf("status=%s progress=%v", st, progress.Value())})
		} else {
			s.sendEvent(c, TestEvent{Type: "status", Text: "status=" + st})
		}
		switch st {
		case "done", "completed", "succeeded", "success":
			return s.emitGrokVideoResult(c, ctx, account, authToken, requestID, statusBody, proxyURL)
		case "failed", "error", "canceled", "cancelled":
			return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video failed: %s", string(statusBody)))
		}
		select {
		case <-ctx.Done():
			return s.sendErrorAndEnd(c, "Grok video poll canceled")
		case <-time.After(3 * time.Second):
		}
	}
	return s.sendErrorAndEnd(c, "Grok video still processing after 60s (request_id="+requestID+")")
}

// emitGrokVideoResult surfaces a playable video URL or downloads /content as data URL.
func (s *AccountTestService) emitGrokVideoResult(c *gin.Context, ctx context.Context, account *Account, authToken, requestID string, statusBody []byte, proxyURL string) error {
	videoURL := firstNonEmpty(
		strings.TrimSpace(gjson.GetBytes(statusBody, "video.url").String()),
		strings.TrimSpace(gjson.GetBytes(statusBody, "url").String()),
		strings.TrimSpace(gjson.GetBytes(statusBody, "video_url").String()),
		strings.TrimSpace(gjson.GetBytes(statusBody, "download_url").String()),
	)
	if videoURL != "" && (strings.HasPrefix(videoURL, "http://") || strings.HasPrefix(videoURL, "https://") || strings.HasPrefix(videoURL, "data:")) {
		s.sendEvent(c, TestEvent{Type: "content", Text: "video ready: " + videoURL + "\n"})
		s.sendEvent(c, TestEvent{Type: "video", VideoURL: videoURL, MimeType: "video/mp4"})
		s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
		return nil
	}

	// Fetch binary content via official /videos/{id}/content (Bearer-authenticated).
	contentURL, err := buildGrokMediaURL(account, s.cfg, GrokMediaEndpointVideoContent, requestID)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok video content URL: %s", err.Error()))
	}
	s.sendEvent(c, TestEvent{Type: "status", Text: "Downloading video content for preview..."})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, contentURL, nil)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Grok video content request")
	}
	s.applyGrokTestRequestHeaders(req, account, authToken, "video/*, application/octet-stream, */*")
	resp, err := s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video content download failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20)) // 64 MiB cap for admin preview
	if resp.StatusCode != http.StatusOK {
		// Fall back to status URL when binary content is unavailable.
		if videoURL != "" {
			s.sendEvent(c, TestEvent{Type: "content", Text: "video completed; content download unavailable, reported url=" + videoURL + "\n"})
			s.sendEvent(c, TestEvent{Type: "video", VideoURL: videoURL, MimeType: "video/mp4"})
			s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			return nil
		}
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok video content returned %d: %s", resp.StatusCode, truncateString(string(body), 300)))
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" || strings.HasPrefix(ct, "application/octet-stream") {
		ct = "video/mp4"
	}
	// Keep only type/subtype for data URL.
	if i := strings.Index(ct, ";"); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	dataURL := "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(body)
	s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("video content downloaded: content-type=%s bytes=%d\n", ct, len(body))})
	s.sendEvent(c, TestEvent{Type: "video", VideoURL: dataURL, MimeType: ct})
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func (s *AccountTestService) testGrokWebSearch(c *gin.Context, ctx context.Context, account *Account, authToken, query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		query = defaultGrokSearchTestQuery
	}

	// Account-test "web_search" mode mirrors the standalone gateway endpoint
	// POST /v1/web_search (not a free-form chat with tools). Implementation still
	// uses the same DoGrokNativeResponsesJSON helper as the gateway handler so
	// results match production search.
	s.prepareGrokTestSSE(c)
	s.sendEvent(c, TestEvent{Type: "test_start", Model: "grok-web-search"})
	s.sendEvent(c, TestEvent{Type: "status", Text: "Calling standalone web_search probe (same as gateway /v1/web_search)..."})

	// Keep parity with handler.buildGrokWebSearchPrompt / include sources.
	const maxResults = 5
	prompt := fmt.Sprintf(
		`Search the web for the user query below. Return ONLY valid JSON with this exact shape: {"results":[{"url":"https://...","title":"page title","snippet":"concise factual summary"}]}. Return at most %d unique results. Every URL must be an actual web_search source. Populate a non-empty title and snippet for every result. Do not wrap the JSON in markdown.

User query:
%s`, maxResults, query)
	payload := map[string]any{
		"model":   grokDefaultResponsesModel,
		"input":   prompt,
		"tools":   []map[string]any{{"type": "web_search"}},
		"include": []string{"web_search_call.action.sources"},
		"store":   false,
		"stream":  false,
	}
	payloadBytes, _ := json.Marshal(payload)

	apiURL, err := buildGrokResponsesURL(account, s.cfg, s.settingService)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok base URL: %s", err.Error()))
	}
	proxyURL, err := s.grokTestProxyURL(ctx, account, apiURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create standalone web_search probe request")
	}
	s.applyGrokTestRequestHeaders(req, account, authToken, "application/json", headerOverrideBodyModel(payloadBytes))

	resp, err := s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("standalone web_search probe failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	s.observeGrokTestResponse(withGrokTeamRateLimitModel(ctx, grokDefaultResponsesModel), account, resp)

	body, _ := readAccountTestResponseBody(c, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return s.sendErrorAndEnd(c, fmt.Sprintf("standalone web_search probe returned %d: %s", resp.StatusCode, string(body)))
	}

	// Normalize like gateway extractGrokWebSearchSources (URL-only sources are enough for connectivity).
	sourceCount := 0
	gjson.GetBytes(body, "output").ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() != "web_search_call" {
			return true
		}
		sources := item.Get("action.sources")
		if sources.IsArray() {
			sourceCount += len(sources.Array())
		}
		return true
	})
	searchCount := countGrokNativeSearchCallsFromJSONBytes(body)
	s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("web_search ok: query=%q tool_calls=%d sources=%d\n", query, searchCount, sourceCount)})
	// Optional: first structured result title if model returned JSON text.
	gjson.GetBytes(body, "output").ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() != "message" {
			return true
		}
		for _, part := range item.Get("content").Array() {
			text := strings.TrimSpace(part.Get("text").String())
			if text == "" {
				continue
			}
			if len(text) > 300 {
				text = text[:300] + "..."
			}
			s.sendEvent(c, TestEvent{Type: "content", Text: text + "\n"})
			return false
		}
		return true
	})
	if searchCount == 0 && sourceCount == 0 {
		return s.sendErrorAndEnd(c, "standalone web_search probe completed but no search sources/tool calls were observed")
	}
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func (s *AccountTestService) testGrokTTS(c *gin.Context, ctx context.Context, account *Account, authToken, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		text = defaultGrokTTSTestText
	}
	apiURL, err := buildGrokVoiceURL(account, s.cfg, "tts")
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok TTS URL: %s", err.Error()))
	}
	proxyURL, err := s.grokTestProxyURL(ctx, account, apiURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	s.prepareGrokTestSSE(c)
	s.sendEvent(c, TestEvent{Type: "test_start", Model: "grok-voice-tts"})
	s.sendEvent(c, TestEvent{Type: "status", Text: "Calling standalone /v1/tts..."})

	// xAI requires `language`; optional voice_id. Prefer the shape that matches
	// live gateway probes (text + language [+ voice_id]).
	payloads := []map[string]any{
		{"text": text, "language": "en", "voice_id": "Ara"},
		{"text": text, "language": "en"},
		{"text": text, "language": "English", "voice_id": "Ara"},
	}
	var lastBody string
	var lastCode int
	for _, payload := range payloads {
		payloadBytes, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
		if err != nil {
			return s.sendErrorAndEnd(c, "Failed to create Grok TTS request")
		}
		s.applyGrokTestRequestHeaders(req, account, authToken, "audio/*, application/json, */*", headerOverrideBodyModel(payloadBytes))
		resp, err := s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
		if err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Grok TTS failed: %s", err.Error()))
		}
		body, _ := readAccountTestResponseBody(c, resp.Body)
		_ = resp.Body.Close()
		s.observeGrokTestResponse(ctx, account, resp)
		lastCode = resp.StatusCode
		lastBody = string(body)
		if resp.StatusCode == http.StatusOK {
			ct := resp.Header.Get("Content-Type")
			if ct == "" {
				ct = "audio/mpeg"
			}
			if i := strings.Index(ct, ";"); i >= 0 {
				ct = strings.TrimSpace(ct[:i])
			}
			// Cap preview size so SSE stays manageable (~4 MiB audio).
			if len(body) > 4<<20 {
				body = body[:4<<20]
			}
			audioURL := "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(body)
			s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("tts ok: content-type=%s bytes=%d\n", ct, len(body))})
			s.sendEvent(c, TestEvent{Type: "audio", AudioURL: audioURL, MimeType: ct})
			s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			return nil
		}
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			break
		}
	}
	return s.sendErrorAndEnd(c, fmt.Sprintf("Grok TTS returned %d: %s", lastCode, lastBody))
}

// testGrokSTT posts audio to /v1/stt. When audioDataURL is set, uses the
// uploaded file; otherwise a tiny synthetic silent WAV for connectivity only.
func (s *AccountTestService) testGrokSTT(c *gin.Context, ctx context.Context, account *Account, authToken, audioDataURL string) error {
	apiURL, err := buildGrokVoiceURL(account, s.cfg, "stt")
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok STT URL: %s", err.Error()))
	}
	proxyURL, err := s.grokTestProxyURL(ctx, account, apiURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	s.prepareGrokTestSSE(c)
	s.sendEvent(c, TestEvent{Type: "test_start", Model: "grok-voice-stt"})

	var audioBytes []byte
	filename := "probe.wav"
	if audioDataURL = strings.TrimSpace(audioDataURL); audioDataURL != "" {
		if err := validateAccountTestDataURL(audioDataURL, "audio/"); err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
		raw, mime, err := decodeAccountTestDataURL(audioDataURL)
		if err != nil {
			return s.sendErrorAndEnd(c, "Invalid audio data URL: "+err.Error())
		}
		audioBytes = raw
		filename = sttFilenameForMIME(mime)
		s.sendEvent(c, TestEvent{Type: "status", Text: "Calling standalone /v1/stt with uploaded audio..."})
		s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("uploaded audio: mime=%s bytes=%d\n", mime, len(audioBytes))})
	} else {
		audioBytes = minimalSilentWAV()
		s.sendEvent(c, TestEvent{Type: "status", Text: "Calling standalone /v1/stt with a synthetic silent WAV..."})
	}

	var bodyBuf bytes.Buffer
	w := multipart.NewWriter(&bodyBuf)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to build STT multipart body")
	}
	if _, err := part.Write(audioBytes); err != nil {
		return s.sendErrorAndEnd(c, "Failed to write STT audio part")
	}
	_ = w.WriteField("model", "grok-stt")
	_ = w.WriteField("language", "en")
	if err := w.Close(); err != nil {
		return s.sendErrorAndEnd(c, "Failed to finalize STT multipart body")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, &bodyBuf)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Grok STT request")
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+authToken)
	if account.IsGrokOAuth() {
		applyGrokCLIHeaders(req.Header)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(bodyBuf.Bytes(), w.FormDataContentType()))

	resp, err := s.accountTestHTTPUpstream().Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok STT failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	s.observeGrokTestResponse(ctx, account, resp)
	respBody, _ := readAccountTestResponseBody(c, resp.Body)
	if resp.StatusCode != http.StatusOK {
		// 4xx on synthetic audio still proves the STT endpoint is wired; report clearly.
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok STT returned %d: %s", resp.StatusCode, string(respBody)))
	}
	text := strings.TrimSpace(gjson.GetBytes(respBody, "text").String())
	if text == "" {
		text = strings.TrimSpace(string(respBody))
		if len(text) > 200 {
			text = text[:200] + "..."
		}
	}
	s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("stt ok: %s\n", text)})
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

// testGrokRealtime dials the standalone xAI Voice Realtime WebSocket
// (wss://api.x.ai/v1/realtime?model=...) to verify auth + endpoint reachability.
// It does not run a full audio session — success is WS handshake, optionally
// enriched with the first server event type when one arrives quickly.
func (s *AccountTestService) testGrokRealtime(c *gin.Context, ctx context.Context, account *Account, authToken, modelID string) error {
	model := strings.TrimSpace(modelID)
	if model == "" {
		model = defaultGrokRealtimeTestModel
	}
	if mapped := strings.TrimSpace(account.GetMappedModel(model)); mapped != "" {
		model = mapped
	}

	base, err := buildGrokVoiceURL(account, s.cfg, "realtime")
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok Realtime URL: %s", err.Error()))
	}
	u, err := url.Parse(base)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid Grok Realtime URL: %s", err.Error()))
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "wss", "ws":
		// already websocket
	default:
		return s.sendErrorAndEnd(c, "Invalid Grok Realtime URL scheme")
	}
	q := u.Query()
	if q.Get("model") == "" {
		q.Set("model", model)
	}
	u.RawQuery = q.Encode()
	wsURL := u.String()
	proxyURL, err := s.grokTestProxyURL(ctx, account, wsURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	s.prepareGrokTestSSE(c)
	s.sendEvent(c, TestEvent{Type: "test_start", Model: model})
	s.sendEvent(c, TestEvent{Type: "status", Text: "Dialing standalone wss /v1/realtime (connectivity probe)..."})
	s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("realtime target: %s\n", redactGrokRealtimeURLForLog(wsURL))})

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+authToken)
	if account.IsGrokOAuth() {
		applyGrokCLIHeaders(headers)
	}
	account.ApplyHeaderOverrides(ctx, headers, q.Get("model"))

	dialer := s.grokWSDialer
	if dialer == nil {
		dialer = newDefaultOpenAIWSClientDialer()
	}

	dialCtx, cancel := context.WithTimeout(ctx, grokRealtimeProbeTimeout)
	defer cancel()

	conn, status, _, dialErr := dialer.Dial(dialCtx, wsURL, headers, proxyURL)
	if dialErr != nil {
		detail := dialErr.Error()
		var hs *openAIWSHandshakeError
		if errors.As(dialErr, &hs) && len(hs.Body) > 0 {
			body := strings.TrimSpace(string(hs.Body))
			if len(body) > 300 {
				body = body[:300] + "..."
			}
			detail = fmt.Sprintf("%s body=%s", detail, body)
		}
		if status > 0 {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Grok Realtime WS handshake failed (HTTP %d): %s", status, detail))
		}
		return s.sendErrorAndEnd(c, fmt.Sprintf("Grok Realtime WS dial failed: %s", detail))
	}
	defer func() { _ = conn.Close() }()

	s.sendEvent(c, TestEvent{Type: "content", Text: "realtime ws handshake ok\n"})

	// Best-effort: read one server event if it arrives quickly (session.created etc.).
	// Handshake alone is enough for connectivity; missing first event is not a failure.
	readCtx, readCancel := context.WithTimeout(ctx, 3*time.Second)
	defer readCancel()
	if msg, readErr := conn.ReadMessage(readCtx); readErr == nil && len(msg) > 0 {
		eventType := strings.TrimSpace(gjson.GetBytes(msg, "type").String())
		if eventType == "" {
			eventType = "unknown"
		}
		preview := strings.TrimSpace(string(msg))
		if len(preview) > 240 {
			preview = preview[:240] + "..."
		}
		s.sendEvent(c, TestEvent{
			Type: "content",
			Text: fmt.Sprintf("realtime first event: type=%s payload=%s\n", eventType, preview),
		})
	} else {
		s.sendEvent(c, TestEvent{
			Type: "content",
			Text: "realtime handshake succeeded (no server event within 3s; still connectivity OK)\n",
		})
	}

	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

// validateAccountTestDataURL ensures data URLs are well-formed and size-bounded.
func validateAccountTestDataURL(raw, requiredPrefix string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("media data URL is empty")
	}
	if !strings.HasPrefix(raw, "data:") {
		return fmt.Errorf("media must be a data: URL (data:<mime>;base64,...)")
	}
	// Rough size check before decode (base64 expands ~4/3).
	if len(raw) > maxAccountTestMediaBytes*2 {
		return fmt.Errorf("media data URL exceeds size limit")
	}
	_, mime, err := decodeAccountTestDataURL(raw)
	if err != nil {
		return err
	}
	if requiredPrefix != "" && !strings.HasPrefix(strings.ToLower(mime), strings.ToLower(requiredPrefix)) {
		return fmt.Errorf("expected media type prefix %q, got %q", requiredPrefix, mime)
	}
	return nil
}

// normalizeAccountTestImageDataURL validates an image data URL, enforces xAI
// minimum dimensions (8x8), and rewrites to a clean data:image/<type>;base64,... form.
func normalizeAccountTestImageDataURL(raw string) (string, error) {
	if err := validateAccountTestDataURL(raw, "image/"); err != nil {
		return "", err
	}
	data, mime, err := decodeAccountTestDataURL(raw)
	if err != nil {
		return "", err
	}
	// Soft cap decoded bytes (~4 MiB) for edit payloads to avoid upstream/proxy EOF.
	const maxDecodedImage = 4 << 20
	if len(data) > maxDecodedImage {
		return "", fmt.Errorf(
			"source image is too large (%d bytes decoded). Please use a smaller image (under ~4 MB) for admin edit tests",
			len(data),
		)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		// Keep raw data URL if decoder does not understand the codec (e.g. webp
		// without golang.org/x/image/webp); still send upstream and let xAI validate.
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
	}
	if cfg.Width < 8 || cfg.Height < 8 {
		return "", fmt.Errorf(
			"source image is too small (%dx%d). xAI requires both width and height to be at least 8 pixels",
			cfg.Width, cfg.Height,
		)
	}
	// Prefer a stable mime from config when known.
	if mime == "" || mime == "application/octet-stream" {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

func isTransientGrokTransportError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "timeout awaiting response")
}

func formatGrokImageTransportError(err error, hasSourceImage bool, payloadBytes int) string {
	base := fmt.Sprintf("Grok image request failed: %s", err.Error())
	if !hasSourceImage {
		return base
	}
	return base + fmt.Sprintf(
		" (edit payload ~%d bytes). Tips: use a smaller source image (<4 MB / lower resolution), ensure the account proxy is stable, and retry. xAI /images/edits expects image as {\"url\":\"data:image/...;base64,...\",\"type\":\"image_url\"}.",
		payloadBytes,
	)
}

func formatGrokImagesAPIError(status int, body []byte, hasSourceImage bool) string {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 800 {
		msg = msg[:800] + "..."
	}
	prefix := fmt.Sprintf("Grok images API returned %d: %s", status, msg)
	lower := strings.ToLower(msg)
	if hasSourceImage && (strings.Contains(lower, "too small") || strings.Contains(lower, "at least 8")) {
		return prefix + " — upload a source image with both width and height ≥ 8 px."
	}
	return prefix
}

func decodeAccountTestDataURL(raw string) (data []byte, mime string, err error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "data:") {
		return nil, "", fmt.Errorf("not a data URL")
	}
	rest := strings.TrimPrefix(raw, "data:")
	comma := strings.Index(rest, ",")
	if comma < 0 {
		return nil, "", fmt.Errorf("invalid data URL (missing comma)")
	}
	meta := rest[:comma]
	payload := rest[comma+1:]
	mime = "application/octet-stream"
	if semi := strings.Index(meta, ";"); semi >= 0 {
		if t := strings.TrimSpace(meta[:semi]); t != "" {
			mime = t
		}
	} else if t := strings.TrimSpace(meta); t != "" {
		mime = t
	}
	if !strings.Contains(strings.ToLower(meta), ";base64") {
		return nil, "", fmt.Errorf("only base64 data URLs are supported")
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		// Some browsers emit URL-safe base64 without padding.
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		if err != nil {
			return nil, "", fmt.Errorf("base64 decode failed: %w", err)
		}
	}
	if len(decoded) == 0 {
		return nil, "", fmt.Errorf("decoded media is empty")
	}
	if len(decoded) > maxAccountTestMediaBytes {
		return nil, "", fmt.Errorf("media exceeds %d byte limit", maxAccountTestMediaBytes)
	}
	return decoded, mime, nil
}

func sttFilenameForMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "audio/mpeg", "audio/mp3":
		return "upload.mp3"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "upload.wav"
	case "audio/webm":
		return "upload.webm"
	case "audio/ogg", "audio/opus":
		return "upload.ogg"
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		return "upload.m4a"
	default:
		return "upload.bin"
	}
}

// redactGrokRealtimeURLForLog strips query secrets while keeping model for diagnostics.
func redactGrokRealtimeURLForLog(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return raw
	}
	// Keep model query only.
	model := u.Query().Get("model")
	u.RawQuery = ""
	if model != "" {
		u.RawQuery = "model=" + url.QueryEscape(model)
	}
	// Never log bearer in fragment/userinfo.
	u.User = nil
	u.Fragment = ""
	return u.String()
}

// minimalSilentWAV returns a valid tiny mono 8kHz 16-bit PCM WAV (~0.05s silence).
func minimalSilentWAV() []byte {
	// 400 samples * 2 bytes = 800 data bytes
	const sampleRate = 8000
	const numSamples = 400
	dataSize := numSamples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:], []byte("RIFF"))
	binary.LittleEndian.PutUint32(buf[4:], uint32(36+dataSize))
	copy(buf[8:], []byte("WAVE"))
	copy(buf[12:], []byte("fmt "))
	binary.LittleEndian.PutUint32(buf[16:], 16) // PCM chunk size
	binary.LittleEndian.PutUint16(buf[20:], 1)  // PCM
	binary.LittleEndian.PutUint16(buf[22:], 1)  // mono
	binary.LittleEndian.PutUint32(buf[24:], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:], sampleRate*2) // byte rate
	binary.LittleEndian.PutUint16(buf[32:], 2)            // block align
	binary.LittleEndian.PutUint16(buf[34:], 16)           // bits
	copy(buf[36:], []byte("data"))
	binary.LittleEndian.PutUint32(buf[40:], uint32(dataSize))
	// samples already zero (silence)
	return buf
}

// testOpenAIChatCompletionsConnection tests an OpenAI-compatible APIKey account
// through the raw /v1/chat/completions endpoint.
func (s *AccountTestService) testOpenAIChatCompletionsConnection(
	c *gin.Context,
	account *Account,
	testModelID string,
	prompt string,
	normalizedBaseURL string,
	authToken string,
	opts ...AccountTestOptions,
) error {
	input, err := prepareAccountTestTextInput(prompt, firstAccountTestOptions(opts))
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	ctx := c.Request.Context()
	apiURL := buildOpenAIChatCompletionsURL(normalizedBaseURL)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	payload := createOpenAIChatCompletionsTestPayload(testModelID, prompt)
	payload["messages"] = []map[string]any{{"role": "user", "content": input.ChatContent("hi")}}
	payloadBytes, _ := json.Marshal(payload)

	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})
	s.sendEvent(c, TestEvent{Type: "status", Text: "正在通过 /v1/chat/completions 测试连接"})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Chat Completions request")
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+authToken)

	// 官方 OpenCode / Command Code 上游收敛为规范客户端 UA，与真实转发路径一致。
	applyOpenCodeUpstreamUserAgent(account, apiURL, req.Header)

	// 账号级请求头覆写：测试请求与真实转发保持一致的最终头
	account.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(payloadBytes))
	applyOpenCodeSessionHeader(c, account, apiURL, req.Header, payloadBytes)

	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	resp, err := s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Chat Completions API (/v1/chat/completions) request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		if resp.StatusCode == http.StatusTooManyRequests {
			s.reconcileOpenAI429State(ctx, account, resp.Header, body)
		}
		if resp.StatusCode == http.StatusUnauthorized && s.accountRepo != nil {
			errMsg := fmt.Sprintf("Chat Completions authentication failed (401): %s", string(body))
			_ = s.accountRepo.SetError(ctx, account.ID, accountTestStoredError(c, errMsg))
		}
		return s.sendErrorAndEnd(c, fmt.Sprintf("Chat Completions API (/v1/chat/completions) returned %d: %s", resp.StatusCode, string(body)))
	}

	return s.processOpenAIChatCompletionsStream(c, resp.Body)
}

// testOpenAICompactConnection probes native remote compaction v2 (streaming
// /responses with a compaction_trigger input item) and persists the resulting
// capability state on the account. The legacy unary /responses/compact
// endpoint has been sunset upstream (404, #5598/#5624) and is no longer probed.
func (s *AccountTestService) testOpenAICompactConnection(c *gin.Context, account *Account, testModelID string) error {
	ctx := c.Request.Context()
	credentialAccount := account
	if account.IsShadow() {
		resolved, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return s.sendErrorAndEnd(c, "Failed to resolve account credentials")
		}
		credentialAccount = resolved
	}

	authToken := ""
	apiURL := ""
	isOAuth := false

	switch {
	case credentialAccount.IsOAuth():
		isOAuth = true
		if !credentialAccount.IsOpenAIAgentIdentity() {
			authToken = credentialAccount.GetOpenAIAccessToken()
		}
		if authToken == "" && !credentialAccount.IsOpenAIAgentIdentity() {
			return s.sendErrorAndEnd(c, "No access token available")
		}
		apiURL = chatgptCodexAPIURL
	case account.Type == AccountTypeAPIKey:
		authToken = account.GetOpenAIProtocolAPIKey()
		if authToken == "" {
			return s.sendErrorAndEnd(c, "No API key available")
		}
		baseURL := account.GetOpenAIBaseURL()
		if baseURL == "" {
			baseURL = "https://api.openai.com"
		}
		normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid base URL: %s", err.Error()))
		}
		apiURL = buildOpenAIResponsesURLForPlatform(account.Platform, normalizedBaseURL)
	default:
		return s.sendErrorAndEnd(c, fmt.Sprintf("Unsupported account type: %s", account.Type))
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// 原生 v2 走普通 /responses 线：OAuth 与真实转发一致做上游模型归一化。
	if isOAuth {
		testModelID = normalizeOpenAIModelForUpstream(credentialAccount, testModelID)
	}
	payloadBytes, _ := json.Marshal(createOpenAICompactProbePayload(testModelID, isOAuth))
	if !agentIdentityTaskRecoveryWasTried(ctx) {
		s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})
	}

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))

	req.Header.Set("Content-Type", "application/json")
	// v2 探测是流式请求；同时补注协商头，与真实 codex 出站线型一致。
	req.Header.Set("Accept", "text/event-stream")
	ensureOpenAIRemoteCompactionV2BetaFeature(req.Header)
	if credentialAccount.IsOpenAIAgentIdentity() {
		authHeaders, authErr := buildAgentIdentityAuthenticationHeaders(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, credentialAccount)
		if authErr != nil {
			return s.sendErrorAndEnd(c, "Failed to build Agent Identity authentication")
		}
		for key, values := range authHeaders {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	applyOpenAICodexProbeHeaders(req.Header)
	if isOAuth {
		enforceCodexIdentityHeadersWithUA(req.Header, credentialAccount.GetOpenAIUserAgent())
	}
	probeSessionID := compactProbeSessionID(account.ID)
	req.Header.Set("Session_ID", probeSessionID)
	req.Header.Set("Conversation_ID", probeSessionID)

	if isOAuth {
		req.Host = "chatgpt.com"
		setOpenAIChatGPTAccountHeaders(req.Header, credentialAccount)
		// 指纹收敛：探测与真实转发走同一个 /responses 端点，身份也必须同构，
		// 否则探测流量会以「缺 x-codex-installation-id + 非收敛 session」的
		// 形态暴露在上游眼里。账号关闭收敛（off）时返回 nil，探测保持原样。
		if fpIDs := resolveCodexFingerprintIDsFromRequest(account, req.Header); fpIDs != nil {
			applyCodexFingerprintHeaders(req.Header, fpIDs)
		}
	}

	// 账号级请求头覆写：测试请求与真实转发保持一致的最终头
	account.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(payloadBytes))

	proxyURL, err := s.prepareOpenAIAccountTestRequest(req, account)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to prepare account test: %s", err.Error()))
	}

	resp, err := s.doOpenAIAccountTestUpstream(req, proxyURL, account, true)
	if err != nil {
		if s.accountRepo != nil {
			updates := buildOpenAICompactProbeExtraUpdates(nil, nil, err, false, time.Now())
			_ = s.accountRepo.UpdateExtra(ctx, account.ID, updates)
			mergeAccountExtra(account, updates)
		}
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := readAccountTestResponseBody(c, resp.Body)
	body = redactAgentIdentitySensitiveBodyForAccount(ctx, s.accountRepo, credentialAccount, body)
	if !agentIdentityTaskRecoveryWasTried(ctx) && credentialAccount.IsOpenAIAgentIdentity() && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, body) {
		expectedTaskID := credentialAccount.GetCredential("task_id")
		if err := ensureAgentIdentityTaskForAccount(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, credentialAccount, expectedTaskID); err != nil {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Agent Identity task recovery failed: %s", err.Error()))
		}
		c.Request = c.Request.WithContext(markAgentIdentityTaskRecoveryTried(ctx))
		return s.testOpenAICompactConnection(c, account, testModelID)
	}

	compactionFound := openAICompactProbeFoundCompactionItem(body)
	if s.accountRepo != nil {
		updates := buildOpenAICompactProbeExtraUpdates(resp, body, nil, compactionFound, time.Now())
		var resetAt *time.Time
		if codexUpdates, err := extractOpenAICodexProbeUpdates(resp); err == nil && len(codexUpdates) > 0 {
			updates = mergeExtraUpdates(updates, codexUpdates)
			resetAt = extractCodexFiveHourResetAt(codexUpdates)
		}
		if len(updates) > 0 {
			_ = s.accountRepo.UpdateExtra(ctx, account.ID, updates)
			if resetAt != nil {
				_ = s.accountRepo.UpdateSessionWindowEnd(ctx, account.ID, *resetAt)
			}
			mergeAccountExtra(account, updates)
		}
		// 探测如返回 429,主动同步限流状态,避免后续短时间内继续选中。
		if resp.StatusCode == http.StatusTooManyRequests {
			s.reconcileOpenAI429State(ctx, account, resp.Header, body)
		}
	}

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized && s.accountRepo != nil {
			errMsg := fmt.Sprintf("Authentication failed (401): %s", string(body))
			_ = s.accountRepo.SetError(ctx, account.ID, accountTestStoredError(c, errMsg))
		}
		return s.sendErrorAndEnd(c, fmt.Sprintf("API returned %d: %s", resp.StatusCode, string(body)))
	}

	if !compactionFound {
		return s.sendErrorAndEnd(c, "Upstream returned 2xx without a compaction output item (native remote compaction v2 unsupported on this chain)")
	}

	s.sendEvent(c, TestEvent{Type: "content", Text: "Compact probe succeeded (native remote compaction v2)"})
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func (s *AccountTestService) reconcileOpenAI429State(ctx context.Context, account *Account, headers http.Header, body []byte) {
	if s == nil || s.accountRepo == nil || account == nil {
		return
	}

	if allowsOpenAICodexCredits(account) {
		if s.openaiGatewayService != nil {
			s.openaiGatewayService.handleOpenAIAccountUpstreamError(ctx, account, http.StatusTooManyRequests, headers, body)
		} else if s.rateLimitService != nil {
			s.rateLimitService.HandleUpstreamError(ctx, account, http.StatusTooManyRequests, headers, body)
		}
		return
	}
	persistOpenAI429PlanType(ctx, s.accountRepo, account, body)

	var resetAt *time.Time
	if calculated := calculateOpenAI429ResetTime(headers); calculated != nil {
		resetAt = calculated
	} else if unixTs := parseOpenAIRateLimitResetTime(body); unixTs != nil {
		t := time.Unix(*unixTs, 0)
		resetAt = &t
	}
	if resetAt == nil {
		return
	}

	if err := s.accountRepo.SetRateLimited(ctx, account.ID, *resetAt); err != nil {
		return
	}

	now := time.Now()
	account.RateLimitedAt = &now
	account.RateLimitResetAt = resetAt

	if account.Status == StatusError {
		if err := s.accountRepo.ClearError(ctx, account.ID); err != nil {
			return
		}
		account.Status = StatusActive
		account.ErrorMessage = ""
	}
}

// geminiDefaultTestModel 返回 Gemini 连接测试未指定模型时使用的模型；Google One 账号只能使用其保守模型集。
func geminiDefaultTestModel(account *Account) string {
	if account.IsGeminiGoogleOne() {
		return geminicli.GoogleOneModels[0].ID
	}
	return geminicli.DefaultTestModel
}

// testGeminiAccountConnection tests a Gemini account's connection
func (s *AccountTestService) testGeminiAccountConnection(c *gin.Context, account *Account, modelID string, prompt string, opts ...AccountTestOptions) error {
	ctx := c.Request.Context()

	testModelID := accountTestGeminiModel(account, modelID)
	if account.Platform == PlatformAntigravity && testModelID == "" {
		return s.sendErrorAndEnd(c, fmt.Sprintf("model %s not in whitelist", modelID))
	}

	// Set SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// Create test payload (Gemini format)
	payload, attachmentErr := accountTestGeminiPayload(testModelID, prompt, firstAccountTestOptions(opts))
	if attachmentErr != nil {
		return s.sendErrorAndEnd(c, attachmentErr.Error())
	}

	// Build request based on account type
	var req *http.Request
	var err error

	switch account.Type {
	case AccountTypeAPIKey:
		req, err = s.buildGeminiAPIKeyRequest(ctx, account, testModelID, payload)
	case AccountTypeOAuth:
		req, err = s.buildGeminiOAuthRequest(ctx, account, testModelID, payload)
	case AccountTypeServiceAccount:
		req, err = s.buildGeminiServiceAccountRequest(ctx, account, testModelID, payload)
	default:
		return s.sendErrorAndEnd(c, fmt.Sprintf("Unsupported account type: %s", account.Type))
	}

	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to build request: %s", err.Error()))
	}

	// Send test_start event
	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})

	// Get proxy and execute request
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	resp, err := s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		return s.sendErrorAndEnd(c, fmt.Sprintf("API returned %d: %s", resp.StatusCode, string(body)))
	}

	// Process SSE stream
	return s.processGeminiStream(c, resp.Body)
}

// routeAntigravityTest 路由 Antigravity 账号的测试请求。
// APIKey 类型走原生协议（与 gateway_handler 路由一致），OAuth/Upstream 走 CRS 中转。
func (s *AccountTestService) routeAntigravityTest(c *gin.Context, account *Account, modelID string, prompt string, opts ...AccountTestOptions) error {
	options := firstAccountTestOptions(opts)
	input, err := prepareAccountTestTextInput(prompt, options)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	options.textInput = input
	opts = []AccountTestOptions{options}
	settings := s.settingService
	if settings == nil && s.antigravityGatewayService != nil {
		settings = s.antigravityGatewayService.settingService
	}
	account, err = hydrateAntigravityModelDefaults(c.Request.Context(), settings, account)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if account.UsesAntigravityIDE() {
		modelID = antigravityIDEConnectionTestModel(modelID)
	} else {
		modelID = antigravityConnectionTestModel(modelID)
	}
	mappedModel := ""
	if account.UsesAntigravityIDE() {
		mappedModel, err = resolveAntigravityIDECallModel(account, modelID, options.antigravityIDERoute)
		if err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
	} else {
		mappedModel = mapAntigravityModel(account, modelID)
	}
	if mappedModel == "" {
		return s.sendErrorAndEnd(c, fmt.Sprintf("model %s not in whitelist", modelID))
	}
	if account.Type == AccountTypeAPIKey {
		if _, err := accountTestGeminiImageConfig(mappedModel, options); err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
		if options.hasGeminiImageOptions() && !strings.HasPrefix(mappedModel, "gemini-") {
			return s.sendErrorAndEnd(c, "Gemini image options require the Gemini image test route")
		}
		if strings.HasPrefix(mappedModel, "gemini-") {
			return s.testGeminiAccountConnection(c, account, modelID, prompt, opts...)
		}
		return s.testClaudeAccountConnection(c, account, modelID, opts...)
	}
	return s.testAntigravityAccountConnection(c, account, modelID, prompt, opts...)
}

// testAntigravityAccountConnection tests an Antigravity account's connection
// 支持 Claude 和 Gemini 两种协议，使用非流式请求
func (s *AccountTestService) testAntigravityAccountConnection(c *gin.Context, account *Account, modelID string, prompt string, opts ...AccountTestOptions) error {
	ctx := c.Request.Context()

	testModelID := antigravityConnectionTestModel(modelID)
	if account.UsesAntigravityIDE() {
		testModelID = antigravityIDEConnectionTestModel(modelID)
	}

	if account.UsesAntigravityIDE() && s.antigravityIDEGatewayService == nil || !account.UsesAntigravityIDE() && s.antigravityGatewayService == nil {
		return s.sendErrorAndEnd(c, "Antigravity gateway service not configured")
	}

	// Set SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// Send test_start event
	s.sendEvent(c, TestEvent{Type: "test_start", Model: testModelID})

	// 调用 AntigravityGatewayService.TestConnectionWithPrompt（复用协议转换逻辑）
	var result *TestConnectionResult
	var err error
	if account.UsesAntigravityIDE() {
		result, err = s.antigravityIDEGatewayService.TestConnectionWithPrompt(ctx, account, testModelID, prompt, opts...)
	} else {
		result, err = s.antigravityGatewayService.TestConnectionWithPrompt(ctx, account, testModelID, prompt, opts...)
	}
	if err != nil {
		var responseErr *antigravityTestResponseError
		if errors.As(err, &responseErr) {
			return s.sendAccountTestError(c, responseErr.code, err.Error())
		}
		return s.sendErrorAndEnd(c, err.Error())
	}

	// 发送响应内容
	if result.Text != "" {
		s.sendEvent(c, TestEvent{Type: "content", Text: result.Text})
	}
	for _, img := range result.Images {
		s.sendEvent(c, TestEvent{
			Type:     "image",
			ImageURL: img.ImageURL,
			MimeType: img.MimeType,
		})
	}

	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func antigravityConnectionTestModel(modelID string) string {
	if modelID == "" {
		return defaultAntigravityTestModel
	}
	return modelID
}

// buildGeminiAPIKeyRequest builds request for Gemini API Key accounts
func (s *AccountTestService) buildGeminiAPIKeyRequest(ctx context.Context, account *Account, modelID string, payload []byte) (*http.Request, error) {
	apiKey := account.GetCredential("api_key")
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("no API key available")
	}

	baseURL := account.GetCredential("base_url")
	if baseURL == "" {
		baseURL = geminicli.AIStudioBaseURL
	}
	normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return nil, err
	}

	// Use streamGenerateContent for real-time feedback
	fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, modelID, "streamGenerateContent", true)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", fullURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

	return req, nil
}

// buildGeminiOAuthRequest builds request for Gemini OAuth accounts
func (s *AccountTestService) buildGeminiOAuthRequest(ctx context.Context, account *Account, modelID string, payload []byte) (*http.Request, error) {
	if s.geminiTokenProvider == nil {
		return nil, fmt.Errorf("gemini token provider not configured")
	}

	// Get access token (auto-refreshes if needed)
	accessToken, err := s.geminiTokenProvider.GetAccessToken(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("failed to get access token: %w", err)
	}

	projectID := strings.TrimSpace(account.GetCredential("project_id"))
	if projectID == "" {
		// AI Studio OAuth mode (no project_id): call generativelanguage API directly with Bearer token.
		baseURL := account.GetCredential("base_url")
		if strings.TrimSpace(baseURL) == "" {
			baseURL = geminicli.AIStudioBaseURL
		}
		normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return nil, err
		}
		fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, modelID, "streamGenerateContent", true)
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+accessToken)
		return req, nil
	}

	// Code Assist mode (with project_id)
	return s.buildCodeAssistRequest(ctx, accessToken, projectID, modelID, payload)
}

func (s *AccountTestService) buildGeminiServiceAccountRequest(ctx context.Context, account *Account, modelID string, payload []byte) (*http.Request, error) {
	fullURL, err := buildVertexGeminiAccountURL(account, modelID, "streamGenerateContent", true, "")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := setVertexGeminiAuth(ctx, req, account, s.geminiTokenProvider); err != nil {
		return nil, fmt.Errorf("failed to authenticate vertex request: %w", err)
	}
	return req, nil
}

// buildCodeAssistRequest builds request for Google Code Assist API (used by Gemini CLI and Antigravity)
func (s *AccountTestService) buildCodeAssistRequest(ctx context.Context, accessToken, projectID, modelID string, payload []byte) (*http.Request, error) {
	var inner map[string]any
	if err := json.Unmarshal(payload, &inner); err != nil {
		return nil, err
	}

	wrapped := map[string]any{
		"model":   modelID,
		"project": projectID,
		"request": inner,
	}
	wrappedBytes, _ := json.Marshal(wrapped)

	normalizedBaseURL, err := s.validateUpstreamBaseURL(geminicli.GeminiCliBaseURL)
	if err != nil {
		return nil, err
	}
	fullURL := fmt.Sprintf("%s/v1internal:streamGenerateContent?alt=sse", normalizedBaseURL)

	req, err := http.NewRequestWithContext(ctx, "POST", fullURL, bytes.NewReader(wrappedBytes))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", geminicli.GeminiCLIUserAgent)

	return req, nil
}

// processGeminiStream processes SSE stream from Gemini API
func (s *AccountTestService) processGeminiStream(c *gin.Context, body io.Reader) error {
	reader := bufio.NewReader(body)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				if c.Request.Context().Value(intelligenceTextEventKey{}) != nil {
					return s.sendErrorAndEnd(c, "missing_terminal")
				}
				s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
				return nil
			}
			return s.sendErrorAndEnd(c, fmt.Sprintf("Stream read error: %s", err.Error()))
		}

		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "data: ") {
			continue
		}

		jsonStr := strings.TrimPrefix(line, "data: ")
		if jsonStr == "[DONE]" {
			s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			return nil
		}

		var data map[string]any
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}

		// Support two Gemini response formats:
		// - AI Studio: {"candidates": [...]}
		// - Gemini CLI: {"response": {"candidates": [...]}}
		if resp, ok := data["response"].(map[string]any); ok && resp != nil {
			data = resp
		}
		if candidates, ok := data["candidates"].([]any); ok && len(candidates) > 0 {
			if candidate, ok := candidates[0].(map[string]any); ok {
				// Extract content first (before checking completion)
				if content, ok := candidate["content"].(map[string]any); ok {
					if parts, ok := content["parts"].([]any); ok {
						for _, part := range parts {
							if partMap, ok := part.(map[string]any); ok {
								if text, ok := partMap["text"].(string); ok && text != "" {
									s.sendEvent(c, TestEvent{Type: "content", Text: text})
								}
								if inlineData, ok := partMap["inlineData"].(map[string]any); ok {
									mimeType, _ := inlineData["mimeType"].(string)
									data, _ := inlineData["data"].(string)
									if strings.HasPrefix(strings.ToLower(mimeType), "image/") && data != "" {
										s.sendEvent(c, TestEvent{
											Type:     "image",
											ImageURL: fmt.Sprintf("data:%s;base64,%s", mimeType, data),
											MimeType: mimeType,
										})
									}
								}
							}
						}
					}
				}

				// Check for completion after extracting content
				if finishReason, ok := candidate["finishReason"].(string); ok && finishReason != "" {
					s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
					return nil
				}
			}
		}

		// Handle errors
		if errData, ok := data["error"].(map[string]any); ok {
			errorMsg := "Unknown error"
			if msg, ok := errData["message"].(string); ok {
				errorMsg = msg
			}
			return s.sendErrorAndEnd(c, errorMsg)
		}
	}
}

// createOpenAITestPayload creates a test payload for OpenAI Responses API
func createOpenAITestPayload(modelID string, isOAuth bool) map[string]any {
	payload := map[string]any{
		"model": modelID,
		"input": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{
						"type": "input_text",
						"text": "hi",
					},
				},
			},
		},
		"stream": true,
	}

	// OAuth accounts using ChatGPT internal API require store: false
	if isOAuth {
		payload["store"] = false
	}

	// All accounts require instructions for Responses API
	payload["instructions"] = openai.DefaultInstructions

	return payload
}

func createOpenAIChatCompletionsTestPayload(modelID string, prompt string) map[string]any {
	testPrompt := prompt
	if strings.TrimSpace(testPrompt) == "" {
		testPrompt = "hi"
	}

	return map[string]any{
		"model": modelID,
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": testPrompt,
			},
		},
		"stream": true,
	}
}

// processClaudeStream processes the SSE stream from Claude API
func (s *AccountTestService) processClaudeStream(c *gin.Context, body io.Reader) error {
	reader := bufio.NewReader(body)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				if c.Request.Context().Value(intelligenceTextEventKey{}) != nil {
					return s.sendErrorAndEnd(c, "missing_terminal")
				}
				s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
				return nil
			}
			return s.sendErrorAndEnd(c, fmt.Sprintf("Stream read error: %s", err.Error()))
		}

		line = strings.TrimSpace(line)
		if line == "" || !sseDataPrefix.MatchString(line) {
			continue
		}

		jsonStr := sseDataPrefix.ReplaceAllString(line, "")
		if jsonStr == "[DONE]" {
			s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			return nil
		}

		var data map[string]any
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}

		eventType, _ := data["type"].(string)

		switch eventType {
		case "content_block_delta":
			if delta, ok := data["delta"].(map[string]any); ok {
				if text, ok := delta["text"].(string); ok {
					s.sendEvent(c, TestEvent{Type: "content", Text: text})
				}
			}
		case "message_stop":
			s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			return nil
		case "error":
			errorMsg := "Unknown error"
			if errData, ok := data["error"].(map[string]any); ok {
				if msg, ok := errData["message"].(string); ok {
					errorMsg = msg
				}
			}
			return s.sendErrorAndEnd(c, errorMsg)
		}
	}
}

// processOpenAIChatCompletionsStream processes SSE chunks from the
// OpenAI-compatible Chat Completions API.
func (s *AccountTestService) processOpenAIChatCompletionsStream(c *gin.Context, body io.Reader) error {
	reader := bufio.NewReader(body)
	seenJSON := false
	seenFinish := false

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				if seenFinish {
					s.sendEvent(c, TestEvent{Type: "status", Text: "已通过 /v1/chat/completions 验证"})
					s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
					return nil
				}
				if seenJSON {
					return s.sendErrorAndEnd(c, "Chat Completions stream from /v1/chat/completions ended before [DONE]")
				}
				return s.sendErrorAndEnd(c, "Invalid Chat Completions response from /v1/chat/completions: expected SSE JSON data")
			}
			return s.sendErrorAndEnd(c, fmt.Sprintf("Chat Completions stream read error from /v1/chat/completions: %s", err.Error()))
		}

		line = strings.TrimSpace(line)
		if line == "" || !sseDataPrefix.MatchString(line) {
			continue
		}

		jsonStr := sseDataPrefix.ReplaceAllString(line, "")
		if jsonStr == "[DONE]" {
			s.sendEvent(c, TestEvent{Type: "status", Text: "已通过 /v1/chat/completions 验证"})
			s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			return nil
		}

		var data map[string]any
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			return s.sendErrorAndEnd(c, "Invalid Chat Completions response from /v1/chat/completions: expected JSON data")
		}
		seenJSON = true

		if errData, ok := data["error"].(map[string]any); ok {
			errorMsg := "Chat Completions API (/v1/chat/completions) returned an error"
			if msg, ok := errData["message"].(string); ok && msg != "" {
				errorMsg = msg
			}
			return s.sendErrorAndEnd(c, fmt.Sprintf("Chat Completions API (/v1/chat/completions) error: %s", errorMsg))
		}

		choices, ok := data["choices"].([]any)
		if !ok {
			continue
		}
		for _, choiceValue := range choices {
			choice, ok := choiceValue.(map[string]any)
			if !ok {
				continue
			}
			if delta, ok := choice["delta"].(map[string]any); ok {
				if text, ok := delta["content"].(string); ok && text != "" {
					s.sendEvent(c, TestEvent{Type: "content", Text: text})
				}
			}
			if message, ok := choice["message"].(map[string]any); ok {
				if text, ok := message["content"].(string); ok && text != "" {
					s.sendEvent(c, TestEvent{Type: "content", Text: text})
				}
			}
			if finishReason, ok := choice["finish_reason"].(string); ok && finishReason != "" {
				seenFinish = true
			}
		}
	}
}

// processOpenAIStream processes the SSE stream from OpenAI Responses API
func (s *AccountTestService) processOpenAIStream(c *gin.Context, body io.Reader) error {
	var textParts accountTestResponseText
	var parser accountTestSSEFrameParser
	limit := resolveUpstreamResponseReadLimit(s.cfg)
	bounded := &io.LimitedReader{R: body, N: limit + 1}
	reader := bufio.NewReader(bounded)
	seenCompleted := false
	consume := func(frame openAICompatSSEFrame) error {
		payload := []byte(openAICompatPayloadWithEventType(frame.Data, frame.EventType))
		if strings.TrimSpace(frame.Data) == "[DONE]" {
			return nil
		}
		if !gjson.ValidBytes(payload) {
			return s.sendErrorAndEnd(c, "invalid_response")
		}
		completed, reason := accountTestResponseTerminal(payload)
		if reason != "" {
			message := accountTestSafeErrors[reason]
			if detail := frame.Data; detail != "" {
				message += ": " + detail
			}
			return s.sendAccountTestError(c, reason, message)
		}
		seenCompleted = seenCompleted || completed
		textParts.consume(gjson.ParseBytes(payload), func(text string) { s.sendEvent(c, TestEvent{Type: "content", Text: text}) })
		return nil
	}
	for {
		line, readErr := reader.ReadString('\n')
		if bounded.N == 0 {
			return s.sendErrorAndEnd(c, fmt.Sprintf("Upstream response exceeded account test read limit (%d bytes)", limit))
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if frame, ready := parser.AddLine(line); ready {
			if err := consume(frame); err != nil {
				return err
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return s.sendErrorAndEnd(c, fmt.Sprintf("Stream read error: %s", readErr))
			}
			break
		}
	}
	if frame, ready := parser.Finish(); ready {
		if err := consume(frame); err != nil {
			return err
		}
	}
	if c.Request != nil && c.Request.Context().Err() != nil {
		return s.sendErrorAndEnd(c, "cancelled")
	}
	if !seenCompleted {
		return s.sendErrorAndEnd(c, "missing_terminal")
	}
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

// accountTestResponseText tracks snapshots per item/part, never across unrelated text.
// Missing identifiers use output/part zero for compatibility with older upstreams.
type accountTestResponseText struct {
	parts   map[string]*accountTestResponseTextPart
	order   []string
	aliases map[string]string
	last    string
	tail    int
}

type accountTestResponseTextPart struct {
	text string
	sent int
	done bool
}

func (t *accountTestResponseText) key(event gjson.Result, kind string) string {
	if t.aliases == nil {
		t.aliases = make(map[string]string)
	}
	id := event.Get("item_id").String()
	if id == "" {
		id = event.Get("item.id").String()
	}
	index := event.Get("output_index").String()
	if index == "" {
		index = "0"
	}
	if id != "" {
		if event.Get("output_index").Exists() {
			t.aliases[id] = index
			for key, text := range t.parts {
				if strings.HasPrefix(key, id+"/") {
					newKey := index + strings.TrimPrefix(key, id)
					t.parts[newKey] = text
					delete(t.parts, key)
					for i := range t.order {
						if t.order[i] == key {
							t.order[i] = newKey
						}
					}
					if t.last == key {
						t.last = newKey
					}
				}
			}
		}
		if alias, ok := t.aliases[id]; ok {
			index = alias
		} else {
			index = id
		}
	}
	part := event.Get("content_index").String()
	if part == "" {
		part = event.Get("summary_index").String()
	}
	if part == "" {
		part = "0"
	}
	return index + "/" + part + "/" + kind
}

func (t *accountTestResponseText) emit(key, text string, snapshot bool, send func(string)) {
	if t.parts == nil {
		t.parts = make(map[string]*accountTestResponseTextPart)
	}
	part := t.parts[key]
	if part == nil {
		part = &accountTestResponseTextPart{}
		t.parts[key] = part
		t.order = append(t.order, key)
	}
	if snapshot {
		if strings.HasPrefix(part.text, text) {
			return
		}
		if strings.HasPrefix(text, part.text) {
			text = text[len(part.text):]
		}
	}
	part.text += text
	t.flush(send)
}

// Keep later parts buffered until earlier parts are final: append-only content
// cannot insert a completed snapshot's missing suffix before text already sent.
func (t *accountTestResponseText) flush(send func(string)) {
	for _, key := range t.order {
		part := t.parts[key]
		text := part.text[part.sent:]
		if text != "" {
			prefix := ""
			if t.last != "" && t.last != key {
				separator := 2
				kind := key[strings.LastIndex(key, "/")+1:]
				// Reasoning/progress parts render as consecutive log lines. Only
				// adjust our synthetic separator; keep upstream whitespace intact.
				if (kind == "reasoning_summary_text" || kind == "reasoning_text" || kind == "progress") && strings.HasSuffix(t.last, "/"+kind) {
					separator = 1
				}
				n := t.tail + len(text) - len(strings.TrimLeft(text, "\n"))
				if n < separator {
					prefix = strings.Repeat("\n", separator-n)
				}
			}
			send(prefix + text)
			chunk := prefix + text
			n := len(chunk) - len(strings.TrimRight(chunk, "\n"))
			if n == len(chunk) {
				t.tail += n
			} else {
				t.tail = n
			}
			part.sent = len(part.text)
			t.last = key
		}
		if !part.done {
			break
		}
	}
}

func (t *accountTestResponseText) finish(key string, send func(string)) {
	if part := t.parts[key]; part != nil {
		part.done = true
	}
	t.flush(send)
}

func (t *accountTestResponseText) item(item gjson.Result, index int, send func(string)) {
	meta := map[string]any{"item_id": item.Get("id").String()}
	if index >= 0 {
		meta["output_index"] = index
	}
	for i, part := range item.Get("content").Array() {
		kind := part.Get("type").String()
		if kind != "output_text" && kind != "text" {
			continue
		}
		meta["content_index"] = i
		event, _ := json.Marshal(meta)
		text := part.Get("text").String()
		if !part.Get("text").Exists() {
			text = part.Get("value").String()
		}
		key := t.key(gjson.ParseBytes(event), "output_text")
		t.emit(key, text, true, send)
		t.finish(key, send)
	}
	for i, part := range item.Get("summary").Array() {
		meta["content_index"] = i
		event, _ := json.Marshal(meta)
		key := t.key(gjson.ParseBytes(event), "reasoning_summary_text")
		t.emit(key, part.Get("text").String(), true, send)
		t.finish(key, send)
	}
}

func (t *accountTestResponseText) consume(event gjson.Result, send func(string)) {
	typ := event.Get("type").String()
	kind := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(typ, "response."), ".delta"), ".done")
	switch typ {
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.progress.delta":
		t.emit(t.key(event, kind), event.Get("delta").String(), false, send)
	case "response.output_text.done", "response.reasoning_summary_text.done", "response.reasoning_text.done", "response.progress.done":
		key := t.key(event, kind)
		t.emit(key, event.Get("text").String(), true, send)
		t.finish(key, send)
	case "response.content_part.added", "response.content_part.done":
		part := event.Get("part")
		if part.Get("type").String() == "output_text" {
			key := t.key(event, "output_text")
			t.emit(key, part.Get("text").String(), true, send)
			if typ == "response.content_part.done" {
				t.finish(key, send)
			}
		}
	case "response.output_item.added":
		t.key(event, "output_text")
	case "response.output_item.done":
		index := -1
		if event.Get("output_index").Exists() {
			index = int(event.Get("output_index").Int())
		}
		t.item(event.Get("item"), index, send)
	case "response.completed", "response.done":
		for i, item := range event.Get("response.output").Array() {
			t.item(item, i, send)
		}
		// Older upstreams omit per-part done events (and sometimes snapshots).
		for _, part := range t.parts {
			part.done = true
		}
		t.flush(send)
	}
}

type accountTestOpenAIImageResponseWriter struct {
	gin.ResponseWriter
	target              *gin.Context
	downstream          OpenAIImageProtocol
	requestOutputFormat string
	mu                  sync.Mutex
	raw                 bytes.Buffer
	pending             string
	terminal            bool
	terminalSuccess     bool
	errorMessage        string
	targetWriteErr      error
	hasFinalImage       bool
	completed           bool
	textParts           accountTestResponseText
	emittedImages       map[string]struct{}
	imageMetadata       *accountTestImageMetadata
}

func newAccountTestOpenAIImageResponseWriter(base gin.ResponseWriter, target *gin.Context, downstream OpenAIImageProtocol) *accountTestOpenAIImageResponseWriter {
	return &accountTestOpenAIImageResponseWriter{
		ResponseWriter: base,
		target:         target,
		downstream:     downstream,
		emittedImages:  make(map[string]struct{}),
	}
}

func (w *accountTestOpenAIImageResponseWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, err := w.ResponseWriter.Write(data); err != nil {
		return 0, err
	}
	_, _ = w.raw.Write(data)
	// Streaming formal egress can be emitted for Images/Chat as well as
	// Responses. Decode SSE frames locally so account tests validate the
	// selected downstream protocol instead of the upstream wire protocol.
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	if w.downstream == OpenAIImageProtocolResponses || strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
		w.pending += normalized
		w.consumeSSEFramesLocked(false)
	}
	if w.targetWriteErr != nil {
		return 0, w.targetWriteErr
	}
	return len(data), nil
}

func (w *accountTestOpenAIImageResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *accountTestOpenAIImageResponseWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ResponseWriter.Flush()
}

func (w *accountTestOpenAIImageResponseWriter) emitEventLocked(event TestEvent) bool {
	if w.targetWriteErr != nil || w.terminal || w.target == nil || w.target.Writer == nil {
		return false
	}
	eventJSON, err := json.Marshal(withAccountTestDiagnostics(w.target, withAccountTestModelAudit(w.target, event)))
	if err == nil {
		_, err = fmt.Fprintf(w.target.Writer, "data: %s\n\n", eventJSON)
	}
	if err != nil {
		w.targetWriteErr = err
		w.errorMessage = err.Error()
		w.terminal = true
		return false
	}
	w.target.Writer.Flush()
	return true
}

func (w *accountTestOpenAIImageResponseWriter) consumeSSEFramesLocked(final bool) {
	for {
		index := strings.Index(w.pending, "\n\n")
		if index < 0 {
			break
		}
		frame := w.pending[:index]
		w.pending = w.pending[index+2:]
		w.consumeSSEFrameLocked(frame)
	}
	if final && strings.TrimSpace(w.pending) != "" {
		w.consumeSSEFrameLocked(w.pending)
		w.pending = ""
	}
}

func (w *accountTestOpenAIImageResponseWriter) consumeSSEFrameLocked(frame string) {
	var dataLines []string
	for _, line := range strings.Split(frame, "\n") {
		line = strings.TrimSpace(line)
		if !sseDataPrefix.MatchString(line) {
			continue
		}
		dataLines = append(dataLines, sseDataPrefix.ReplaceAllString(line, ""))
	}
	if len(dataLines) == 0 {
		return
	}
	payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
	if payload == "" || payload == "[DONE]" || !gjson.Valid(payload) {
		return
	}
	w.consumeResponsesPayloadLocked([]byte(payload))
}

func (w *accountTestOpenAIImageResponseWriter) consumeResponsesPayloadLocked(payload []byte) {
	eventType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
	w.textParts.consume(gjson.ParseBytes(payload), w.emitContentLocked)
	switch eventType {
	case "response.image_generation_call.partial_image", "image_generation.partial_image", "image_edit.partial_image":
		w.emitImageLocked(
			gjson.GetBytes(payload, "url").String(),
			firstNonEmpty(gjson.GetBytes(payload, "partial_image_b64").String(), gjson.GetBytes(payload, "b64_json").String()),
			gjson.GetBytes(payload, "output_format").String(),
			false,
		)
	case "response.image_generation_call.completed":
		w.emitImageLocked(
			gjson.GetBytes(payload, "url").String(),
			gjson.GetBytes(payload, "result").String(),
			gjson.GetBytes(payload, "output_format").String(),
			true,
		)
	case "image_generation.completed", "image_edit.completed":
		w.emitImageLocked(
			gjson.GetBytes(payload, "url").String(),
			firstNonEmpty(gjson.GetBytes(payload, "b64_json").String(), gjson.GetBytes(payload, "result").String()),
			gjson.GetBytes(payload, "output_format").String(),
			true,
		)
		if w.downstream != OpenAIImageProtocolResponses {
			w.completed = true
		}
	case "response.output_item.done":
		w.consumeResponsesOutputItemLocked(gjson.GetBytes(payload, "item"))
	case "response.completed", "response.done":
		response := gjson.GetBytes(payload, "response")
		if response.Exists() {
			w.consumeResponsesEnvelopeLocked(response)
		}
		if w.terminal {
			return
		}
		if !w.hasFinalImage {
			w.failLocked("No final image returned from responses API")
			return
		}
		w.completed = true
	case "response.failed", "response.incomplete", "error":
		w.failLocked(extractAccountTestOpenAIImageResponseError(payload, eventType))
	}
}

func (w *accountTestOpenAIImageResponseWriter) consumeResponsesEnvelopeLocked(response gjson.Result) {
	if !response.Exists() {
		return
	}
	if status := strings.ToLower(strings.TrimSpace(response.Get("status").String())); status == "failed" || status == "incomplete" {
		message := strings.TrimSpace(response.Get("error.message").String())
		if message == "" {
			message = "OpenAI image response " + status
		}
		w.failLocked(message)
		return
	}
	for i, item := range response.Get("output").Array() {
		w.textParts.item(item, i, w.emitContentLocked)
		w.consumeResponsesOutputItemLocked(item)
	}
}

func (w *accountTestOpenAIImageResponseWriter) consumeResponsesJSONEnvelopeLocked(response gjson.Result) {
	w.consumeResponsesEnvelopeLocked(response)
	if w.terminal {
		return
	}
	status := strings.ToLower(strings.TrimSpace(response.Get("status").String()))
	if status != "completed" {
		return
	}
	if !w.hasFinalImage {
		w.failLocked("No final image returned from responses API")
		return
	}
	w.completed = true
}

func (w *accountTestOpenAIImageResponseWriter) consumeResponsesOutputItemLocked(item gjson.Result) {
	if !item.Exists() {
		return
	}
	switch strings.TrimSpace(item.Get("type").String()) {
	case "image_generation_call", "image_generation":
		if revisedPrompt := item.Get("revised_prompt").String(); revisedPrompt != "" {
			w.textParts.emit("revised_prompt/"+item.Get("id").String(), revisedPrompt, true, w.emitContentLocked)
		}
		w.emitImageLocked(item.Get("url").String(), item.Get("result").String(), item.Get("output_format").String(), true)
	case "message":
		// Text snapshots are consumed with item/part metadata by textParts.
	}
}

func (w *accountTestOpenAIImageResponseWriter) emitContentLocked(text string) {
	if text == "" || w.terminal {
		return
	}
	if !w.emitEventLocked(TestEvent{Type: "content", Text: text}) {
		return
	}
}

func (w *accountTestOpenAIImageResponseWriter) emitImageLocked(imageURL, base64Payload, outputFormat string, finalImage bool) {
	if w.terminal {
		return
	}
	imageURL = strings.TrimSpace(imageURL)
	base64Payload = strings.TrimSpace(base64Payload)
	mimeType := openAIImageOutputMIMEType(firstNonEmpty(strings.TrimSpace(outputFormat), w.requestOutputFormat))
	if mimeType == "" {
		mimeType = "image/png"
	}
	if imageURL == "" && base64Payload != "" {
		imageURL = "data:" + mimeType + ";base64," + stripOpenAIImageDataURLBase64Payload(base64Payload)
	}
	if imageURL == "" {
		return
	}
	if finalImage {
		w.hasFinalImage = true
	}
	if dataMIME := openAIImageDataURLMIMEType(imageURL); dataMIME != "" {
		mimeType = dataMIME
	}
	if _, exists := w.emittedImages[imageURL]; exists {
		return
	}
	w.emittedImages[imageURL] = struct{}{}
	event := withAccountTestImageByteSize(TestEvent{Type: "image", ImageURL: imageURL, MimeType: mimeType})
	_ = w.emitEventLocked(w.imageMetadata.enrich(event))
}

func (w *accountTestOpenAIImageResponseWriter) completeLocked() {
	if w.terminal {
		return
	}
	if !w.emitEventLocked(TestEvent{Type: "test_complete", Success: true}) {
		return
	}
	w.terminal = true
	w.terminalSuccess = true
}

func (w *accountTestOpenAIImageResponseWriter) failLocked(message string) {
	if w.terminal {
		return
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "OpenAI image test failed"
	}
	w.errorMessage = message
	if !w.emitEventLocked(TestEvent{Type: "error", Error: message}) {
		return
	}
	w.terminal = true
}

func (w *accountTestOpenAIImageResponseWriter) fail(message string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failLocked(message)
}

func (w *accountTestOpenAIImageResponseWriter) finalize() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.downstream == OpenAIImageProtocolResponses {
		w.consumeSSEFramesLocked(true)
		if !w.terminal && gjson.ValidBytes(w.raw.Bytes()) {
			envelope := gjson.ParseBytes(w.raw.Bytes())
			if nested := envelope.Get("response"); nested.Exists() {
				envelope = nested
			}
			w.consumeResponsesJSONEnvelopeLocked(envelope)
		}
		if !w.terminal {
			if w.completed {
				w.completeLocked()
			} else {
				w.failLocked("Responses image stream ended before a completed terminal event")
			}
		}
	} else if !w.terminal {
		if strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
			w.consumeSSEFramesLocked(true)
			if !w.terminal && !w.completed {
				w.failLocked("Images stream ended before a completed terminal event")
			}
		} else {
			w.consumeImagesBodyLocked(w.raw.Bytes())
		}
		if !w.terminal {
			if w.hasFinalImage {
				w.completeLocked()
			} else {
				w.failLocked("No images returned from API")
			}
		}
	}
	if w.targetWriteErr != nil {
		return w.targetWriteErr
	}
	if w.terminalSuccess {
		return nil
	}
	return fmt.Errorf("%s", w.errorMessage)
}

func (w *accountTestOpenAIImageResponseWriter) consumeImagesBodyLocked(body []byte) {
	if !gjson.ValidBytes(body) {
		w.failLocked("Failed to parse image response")
		return
	}
	if message := strings.TrimSpace(gjson.GetBytes(body, "error.message").String()); message != "" {
		w.failLocked(message)
		return
	}
	for _, item := range gjson.GetBytes(body, "data").Array() {
		if revisedPrompt := item.Get("revised_prompt").String(); revisedPrompt != "" {
			w.textParts.emit("revised_prompt/"+item.Get("id").String(), revisedPrompt, true, w.emitContentLocked)
		}
		w.emitImageLocked(item.Get("url").String(), item.Get("b64_json").String(), firstNonEmpty(item.Get("output_format").String(), item.Get("mime_type").String(), gjson.GetBytes(body, "output_format").String()), true)
	}
}

func (w *accountTestOpenAIImageResponseWriter) terminalState() (bool, bool, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.terminal, w.terminalSuccess, w.errorMessage
}

func extractAccountTestOpenAIImageResponseError(payload []byte, eventType string) string {
	for _, path := range []string{"response.error.message", "response.error", "error.message", "error", "message", "response.incomplete_details.reason"} {
		if message := strings.TrimSpace(gjson.GetBytes(payload, path).String()); message != "" {
			return message
		}
	}
	if eventType == "response.incomplete" {
		return "OpenAI image response incomplete"
	}
	return "OpenAI image response failed"
}

func (s *AccountTestService) testOpenAIImageByDownstream(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string, downstream OpenAIImageProtocol, opts ...AccountTestOptions) error {
	return s.testOpenAIImageByDownstreamWithIntro(c, ctx, account, modelID, prompt, downstream, false, opts...)
}

func (s *AccountTestService) testOpenAIImageByDownstreamWithIntro(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string, downstream OpenAIImageProtocol, emitResponsesIntro bool, opts ...AccountTestOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if account == nil {
		return s.sendErrorAndEnd(c, "OpenAI image account is required")
	}
	if downstream != OpenAIImageProtocolImages && downstream != OpenAIImageProtocolResponses {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Unsupported OpenAI image test downstream: %s", downstream))
	}

	modelID = strings.TrimSpace(modelID)
	prompt = strings.TrimSpace(prompt)
	s.startOpenAIImageTestStream(c, modelID)
	requestedSize := strings.TrimSpace(firstAccountTestOptions(opts).ImageSize)
	if _, err := NormalizeAccountTestImageSize(requestedSize); err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}

	task, body, err := buildAccountTestOpenAIImageTask(account, modelID, prompt, downstream, opts...)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	plan, err := planAccountTestOpenAIImageRoute(account, task)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	s.sendEvent(c, TestEvent{Type: "status", Text: "请求协议: " + accountTestOpenAIImageEndpoint(task, downstream, "")})
	if requestedSize == "" {
		s.sendEvent(c, TestEvent{Type: "status", Text: "请求图片尺寸: 未填写（auto）"})
	} else {
		s.sendEvent(c, TestEvent{Type: "status", Text: "请求图片尺寸: " + requestedSize})
	}
	ctx = PrepareOpenAIImageSizeRouting(ctx, task)
	if !openAIImageSizeIsExplicit(requestedSize) {
		s.sendEvent(c, TestEvent{Type: "status", Text: "默认测试尺寸: " + task.imageInputSize() + "（按当前线路与账号允许集合选择，不代表最终生成分辨率）"})
	}
	if err := ValidateOpenAIImageSizeForAccount(ctx, account, task, plan); err != nil {
		if !IsOpenAIImageSizePolicyRejection(err) {
			return s.sendErrorAndEnd(c, err.Error())
		}
		s.sendEvent(c, TestEvent{Type: "content", Text: "管理员指定账号探测：请求尺寸或线路生成档位超出当前图片尺寸调度配置，仍继续验证指定账号；不会自动修改尺寸配置。原因: " + err.Error() + "\n"})
	}
	// Only this internal admin flow may bypass account scheduling policy. Route
	// parsing, protocol validation, authentication and upstream quota still apply.
	ctx = WithOpenAIImageSizePolicyProbe(ctx)

	path := task.Endpoint
	if plan.Upstream == OpenAIImageProtocolResponses {
		path = openAIImageResponsesUpstreamEndpoint
	}
	recorder := httptest.NewRecorder()
	routeContext, _ := gin.CreateTestContext(recorder)
	// The adapter consumes the formal egress emitted to the account-test
	// client, not the selected upstream protocol. Responses is buffered and
	// converted before an Images/Chat downstream test sees it.
	responseProtocol := downstream
	adapter := newAccountTestOpenAIImageResponseWriter(routeContext.Writer, c, responseProtocol)
	adapter.requestOutputFormat = task.OutputFormat
	adapter.imageMetadata = &accountTestImageMetadata{}
	ctx = context.WithValue(ctx, accountTestImageMetadataKey{}, adapter.imageMetadata)
	routeContext.Writer = adapter
	routeRequest := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)).WithContext(ctx)
	contentType := task.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	routeRequest.Header.Set("Content-Type", contentType)
	if upscale := firstAccountTestOptions(opts).ImageUpscale; upscale != nil {
		routeRequest.Header.Set("x-image-upscale", strconv.FormatBool(*upscale))
	}
	if isOpenAIImageAnimatedOrVectorFormat(task.OutputFormat) {
		routeRequest.Header.Set("x-image-upscale", "false")
	}
	// Typed admin options keep their explicit opt-in semantics; normalized defaults
	// are not public request headers and must not implicitly enable postprocessing.
	if err := task.SetOpenAIImageUpscalePolicy(nil, routeRequest.Header.Get("x-image-upscale")); err != nil {
		return err
	}
	if err := firstAccountTestOptions(opts).ApplyImageUpscaleEncoding(task); err != nil {
		return err
	}
	task.imageUpscaleQuality, err = NormalizeImageUpscaleQuality(firstAccountTestOptions(opts).ImageUpscaleQuality)
	if err != nil {
		return err
	}
	task.imageUpscaleSize, err = NormalizeImageUpscaleSize(firstAccountTestOptions(opts).ImageUpscaleSize)
	if err != nil {
		return err
	}
	if downstream == OpenAIImageProtocolResponses {
		progressWriter := NewOpenAIResponsesImageProgressWriter(routeContext, modelID)
		routeRequest = routeRequest.WithContext(WithOpenAIResponsesImageProgressWriter(routeRequest.Context(), progressWriter))
	}
	var upstreamProtocolOnce sync.Once
	routeRequest = routeRequest.WithContext(context.WithValue(routeRequest.Context(), openAIImageRouteObserverKey{}, func(endpoint string, status int) {
		// Report only the first actual endpoint; later fallback diagnostics stay in logs.
		upstreamProtocolOnce.Do(func() {
			s.sendEvent(c, TestEvent{Type: "status", Text: "上游协议: " + endpoint})
		})
		if status != 0 {
			log.Printf("account image test fallback: account_id=%d codex_images_status=%d endpoint=%s", account.ID, status, endpoint)
		}
	}))
	routeContext.Request = routeRequest

	gateway := s.newOpenAIImageTestGateway()
	routeTask := task
	if downstream == OpenAIImageProtocolImages && !account.IsBasispointsExcelShadow() {
		// Keep the upstream probe request at b64_json while asking the internal
		// Images egress to expose a data URL. This preserves the actual artifact
		// MIME type (notably FireFly JPEG/WebP) for the admin preview adapter.
		routeTask = cloneOpenAIImageTask(task)
		routeTask.ResponseFormat = "url"
	}
	mappedModelID := "" // Account mapping is applied once by the upstream adapter.
	_, forwardErr := gateway.ForwardOpenAIImageByRoute(routeRequest.Context(), routeContext, account, routeTask, plan, mappedModelID)
	if forwardErr != nil {
		terminal, _, _ := adapter.terminalState()
		if !terminal {
			adapter.fail(accountTestOpenAIImageErrorMessage(c, forwardErr))
		}
		return forwardErr
	}
	return adapter.finalize()
}

// Map request protocols to endpoint paths. Upstream paths are reported by the
// adapter observer because route protocols alone cannot identify the final endpoint.
func accountTestOpenAIImageEndpoint(task *OpenAIImageTask, protocol OpenAIImageProtocol, capability OpenAIEndpointCapability) string {
	switch protocol {
	case OpenAIImageProtocolResponses:
		return openAIImageResponsesUpstreamEndpoint
	case OpenAIImageProtocolChatCompletions:
		return "/v1/chat/completions"
	case OpenAIImageProtocolBackend:
		return openAIImageBackendUpstreamEndpoint
	case OpenAIImageProtocolImages:
		if capability == OpenAIEndpointCapabilityImagesEdits || task.Endpoint == openAIImagesEditsEndpoint || len(task.InputImageURLs) > 0 {
			return openAIImagesEditsEndpoint
		}
		return openAIImagesGenerationsEndpoint
	default:
		return "未知端点 (" + string(protocol) + ")"
	}
}

func (s *AccountTestService) newOpenAIImageTestGateway() *OpenAIGatewayService {
	if s == nil {
		return &OpenAIGatewayService{}
	}
	if s.openaiGatewayService != nil {
		return s.openaiGatewayService
	}
	return &OpenAIGatewayService{
		accountRepo:          s.accountRepo,
		rateLimitService:     s.rateLimitService,
		httpUpstream:         s.accountTestHTTPUpstream(),
		proxyResolver:        s.proxyResolver,
		cfg:                  s.cfg,
		settingService:       s.settingService,
		openAITokenProvider:  s.openAITokenProvider,
		grokTokenProvider:    s.grokTokenProvider,
		agentIdentityWS:      s.agentIdentityWS,
		fireFlyAdobeAuth:     s.fireFlyAdobeAuth,
		fireFlyAdobeCredits:  s.fireFlyAdobeCredits,
		fireFlyImageClient:   NewFireFlyImageClient(s.httpUpstream, s.proxyResolver),
		fireFlyAnonymousPool: NewFireFlyAnonymousPool(),
	}
}

func validateAccountTestReferenceImage(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	const limit = 6 * 1024 * 1024
	if len(raw) > base64.StdEncoding.EncodedLen(limit)+256 {
		return "", fmt.Errorf("reference image exceeds 6 MiB limit")
	}
	data, mime, err := decodeAccountTestDataURL(raw)
	if err != nil {
		return "", fmt.Errorf("invalid reference image: %w", err)
	}
	mime = strings.ToLower(strings.TrimSpace(mime))
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return "", fmt.Errorf("reference image must use PNG, JPEG, WebP or GIF MIME type")
	}
	if len(data) > limit {
		return "", fmt.Errorf("reference image exceeds 6 MiB limit")
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

var accountTestImageSizePattern = regexp.MustCompile(`^[1-9][0-9]*x[1-9][0-9]*$`)

// NormalizeAccountTestImageSize validates syntax only; the selected upstream owns size constraints.
func NormalizeAccountTestImageSize(size string) (string, error) {
	size = strings.TrimSpace(size)
	if size == "" {
		size = "auto"
	}
	if size != "auto" && imageUpscaleTierEdge(size) == 0 && !accountTestImageSizePattern.MatchString(size) {
		return "", fmt.Errorf("invalid image_size: expected auto, 1k, 2k, 4k or positive WIDTHxHEIGHT (for example 2048x2048)")
	}
	return size, nil
}

// NormalizeAccountTestImageOutput keeps omitted fields compatible with older clients.
func NormalizeAccountTestImageOutput(quality, outputFormat string) (string, string, error) {
	quality = strings.TrimSpace(quality)
	outputFormat = strings.TrimSpace(outputFormat)
	if quality == "" {
		quality = "auto"
	}
	if outputFormat == "" {
		outputFormat = "png"
	}
	switch quality {
	case "auto", "low", "medium", "high", "xhigh", "max":
	default:
		return "", "", fmt.Errorf("invalid quality: expected auto, low, medium, high, xhigh or max")
	}
	switch outputFormat {
	case "png", "jpeg", "webp", "gif", "svg":
	default:
		return "", "", fmt.Errorf("invalid output_format: expected png, jpeg, webp, gif or svg")
	}
	return quality, outputFormat, nil
}

func buildAccountTestOpenAIImageTask(account *Account, modelID, prompt string, downstream OpenAIImageProtocol, opts ...AccountTestOptions) (*OpenAIImageTask, []byte, error) {
	options := firstAccountTestOptions(opts)
	task, body, err := buildAccountTestOpenAIImageTaskWithDefaultSize(account, modelID, prompt, downstream, options, "")
	if err != nil {
		return nil, nil, err
	}
	if openAIImageSizeIsExplicit(options.ImageSize) || len(account.OpenAIImageSizeTiers()) == 0 {
		return task, body, nil
	}
	plan, err := planAccountTestOpenAIImageRoute(account, task)
	if err != nil {
		return nil, nil, err
	}
	// Candidates belong to the actual route profile. Validate both the requested
	// tier and its normalized generation tier before spending any image quota.
	for _, size := range OpenAIImageSizeProbeCandidates(account, plan) {
		candidate, candidateBody, err := buildAccountTestOpenAIImageTaskWithDefaultSize(account, modelID, prompt, downstream, options, size)
		if err != nil {
			continue
		}
		candidatePlan, err := planAccountTestOpenAIImageRoute(account, candidate)
		if err != nil {
			continue
		}
		ctx := PrepareOpenAIImageSizeRouting(context.Background(), candidate)
		if err := ValidateOpenAIImageSizeForAccount(ctx, account, candidate, candidatePlan); err == nil {
			return candidate, candidateBody, nil
		}
	}
	return nil, nil, fmt.Errorf("当前图片尺寸调度配置内没有该线路可执行的默认测试样例；请显式选择 image_size 继续指定账号能力探测（尚未请求上游）")
}

func buildAccountTestOpenAIImageTaskWithDefaultSize(account *Account, modelID, prompt string, downstream OpenAIImageProtocol, options AccountTestOptions, defaultSize string) (*OpenAIImageTask, []byte, error) {
	if err := options.validateImageOutputOptionsForAccount(account); err != nil {
		return nil, nil, err
	}
	nativeFormat := isOpenAIImageAnimatedOrVectorFormat(options.OutputFormat)
	// The admin comparison explicitly opts in; public requests retain their zero default.
	partialImages := 0
	if options.ImageUpscale != nil && *options.ImageUpscale {
		partialImages = 1
	}
	size, err := NormalizeAccountTestImageSize(options.ImageSize)
	if err != nil {
		return nil, nil, err
	}
	if defaultSize != "" {
		size, err = NormalizeAccountTestImageSize(defaultSize)
		if err != nil {
			return nil, nil, err
		}
	}
	quality, outputFormat, err := NormalizeAccountTestImageOutput(options.Quality, options.OutputFormat)
	if err != nil {
		return nil, nil, err
	}
	imageURLs, textFiles, err := validateAccountTestAttachments(options)
	if err != nil {
		return nil, nil, err
	}
	modelID = strings.TrimSpace(modelID)
	prompt = strings.TrimSpace(prompt)
	if modelID == "" {
		return nil, nil, fmt.Errorf("openai image route requires an image model")
	}
	if prompt == "" {
		return nil, nil, fmt.Errorf("prompt is required")
	}
	if downstream == OpenAIImageProtocolResponses {
		content := []any{map[string]any{"type": "input_text", "text": prompt}}
		for _, imageURL := range imageURLs {
			content = append(content, map[string]any{"type": "input_image", "image_url": imageURL})
		}
		for _, file := range textFiles {
			content = append(content, map[string]any{"type": "input_file", "filename": file.FileName, "file_data": "data:" + file.ContentType + ";base64," + base64.StdEncoding.EncodeToString(file.Data)})
		}
		imageTool := map[string]any{"type": "image_generation", "model": modelID, "size": size,
			"quality": quality, "output_format": outputFormat}
		if !nativeFormat {
			imageTool["partial_images"] = partialImages
		}
		if options.FrameCount != nil {
			imageTool["frame_count"] = *options.FrameCount
		}
		if options.FrameDurationMS != nil {
			imageTool["frame_duration_ms"] = *options.FrameDurationMS
		}
		if options.SVG != nil {
			imageTool["svg"] = cloneOpenAIImagesSVGOptions(options.SVG)
		}
		body, err := json.Marshal(map[string]any{
			"model": modelID,
			"input": []any{map[string]any{
				"type":    "message",
				"role":    "user",
				"content": content,
			}},
			"stream":      true,
			"tool_choice": map[string]any{"type": "image_generation"},
			"tools":       []any{imageTool},
		})
		if err != nil {
			return nil, nil, fmt.Errorf("build responses image test request: %w", err)
		}
		task, err := parseAccountTestOpenAIResponsesImageTask(body, account)
		if err != nil {
			return nil, nil, err
		}
		upstreamPartialImages := 0
		task.imageUpstreamPartialImages = &upstreamPartialImages
		return task, body, nil
	}

	request := map[string]any{
		"model": modelID, "prompt": prompt, "n": 1, "response_format": "b64_json", "size": size,
		"quality": quality, "output_format": outputFormat,
	}
	var partialImagesOption *int
	if !nativeFormat {
		partialImagesOption = &partialImages
		request["partial_images"] = partialImages
		if partialImages > 0 {
			request["stream"] = true
		}
	}
	if options.FrameCount != nil {
		request["frame_count"] = *options.FrameCount
	}
	if options.FrameDurationMS != nil {
		request["frame_duration_ms"] = *options.FrameDurationMS
	}
	svg := cloneOpenAIImagesSVGOptions(options.SVG)
	if svg != nil {
		svg.Model = strings.TrimSpace(svg.Model)
		if svg.Reasoning != nil {
			svg.Reasoning.Effort = strings.TrimSpace(svg.Reasoning.Effort)
		}
		request["svg"] = svg
	}
	endpoint := openAIImagesGenerationsEndpoint
	if len(imageURLs) > 0 {
		request["image"] = imageURLs
		endpoint = openAIImagesEditsEndpoint
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, nil, fmt.Errorf("build images test request: %w", err)
	}
	contentType := "application/json"
	if len(textFiles) > 0 || (len(imageURLs) > 0 && account != nil && account.IsOpenAIApiKey() && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesEdits)) {
		// Native edits use image parts; documents remain file parts until the
		// selected route applies its text policy. This builder is admin-only.
		uploads := make([]OpenAIImagesUpload, 0, len(imageURLs))
		for _, imageURL := range imageURLs {
			data, mime, err := decodeAccountTestDataURL(imageURL)
			if err != nil {
				return nil, nil, err
			}
			uploads = append(uploads, OpenAIImagesUpload{FieldName: "image", ContentType: mime, Data: data})
		}
		if len(uploads) > 0 {
			body, contentType, err = buildOpenAIResponsesImagesEditMultipartBody(
				&OpenAIImagesRequest{Prompt: prompt, N: 1, Size: size, Quality: quality, OutputFormat: outputFormat, ResponseFormat: "b64_json", PartialImages: partialImagesOption, Stream: partialImages > 0, FrameCount: options.FrameCount, FrameDurationMS: options.FrameDurationMS}, uploads, modelID)
		} else {
			body, contentType, err = buildAccountTestTextOnlyMultipart(request)
		}
		if err == nil {
			body, contentType, err = appendAccountTestMultipartTextFiles(body, contentType, textFiles)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("build images edit test request: %w", err)
		}
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:    endpoint,
		ContentType: contentType,
		N:           1,
		Body:        body,
	}
	if err := parseOpenAIImagesRequestBody(parsed.ContentType, body, parsed); err != nil {
		return nil, nil, err
	}
	applyOpenAIImagesDefaults(parsed)
	if strings.TrimSpace(parsed.RequestModel) == "" {
		parsed.RequestModel = strings.TrimSpace(parsed.Model)
	}
	webSVG := account != nil && isOpenAIBackendImageRouteAccount(account) && strings.EqualFold(outputFormat, "svg") && parsed.ExplicitModel && parsed.SVG == nil && !IsOpenAIImageGenerationModel(parsed.Model)
	if (account == nil || !account.IsOpenAIFireFly()) && !webSVG {
		if err := validateOpenAIImagesModel(resolveAccountTestOpenAIImageValidationModel(account, parsed.Model)); err != nil {
			return nil, nil, err
		}
	}
	parsed.SizeTier = normalizeOpenAIImageSizeTier(parsed.Size)
	// The admin builder supplies wire defaults for both JSON and multipart.
	// Capability selection must reflect user choices, not those defaults.
	parsed.ExplicitSize = strings.TrimSpace(options.ImageSize) != ""
	parsed.HasNativeOptions = strings.TrimSpace(options.Quality) != "" ||
		strings.TrimSpace(options.OutputFormat) != "" || partialImages > 0
	parsed.RequiredCapability = classifyOpenAIImagesCapability(parsed)
	task, err := OpenAIImagesRequestToTask(parsed, body)
	if err != nil {
		return nil, nil, err
	}
	if !nativeFormat {
		upstreamPartialImages := 0
		task.imageUpstreamPartialImages = &upstreamPartialImages
	}
	return task, body, nil
}

func resolveAccountTestOpenAIImageValidationModel(account *Account, model string) string {
	model = strings.TrimSpace(model)
	if IsOpenAIImageGenerationModel(model) {
		return model
	}
	if account != nil {
		if mapped := strings.TrimSpace(account.GetMappedModel(model)); IsOpenAIImageGenerationModel(mapped) {
			return mapped
		}
		if account.IsOpenAIFireFly() && model != "" {
			return DefaultOpenAIImageGenerationModel
		}
	}
	return model
}

func parseAccountTestOpenAIResponsesImageTask(body []byte, account *Account) (*OpenAIImageTask, error) {
	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if model == "" {
		return nil, fmt.Errorf("responses image route requires an image model")
	}
	validationModel := resolveAccountTestOpenAIImageValidationModel(account, model)
	if validationModel == model {
		return ParseOpenAIResponsesImageTask(body)
	}

	var validation map[string]any
	if err := json.Unmarshal(body, &validation); err != nil {
		return nil, fmt.Errorf("failed to parse request body")
	}
	validation["model"] = validationModel
	if tools, ok := validation["tools"].([]any); ok {
		validatedTools := make([]any, 0, len(tools))
		for _, rawTool := range tools {
			tool, ok := rawTool.(map[string]any)
			if !ok {
				validatedTools = append(validatedTools, rawTool)
				continue
			}
			clonedTool := make(map[string]any, len(tool))
			for key, value := range tool {
				clonedTool[key] = value
			}
			if strings.EqualFold(strings.TrimSpace(fmt.Sprint(clonedTool["type"])), "image_generation") {
				clonedTool["model"] = validationModel
			}
			validatedTools = append(validatedTools, clonedTool)
		}
		validation["tools"] = validatedTools
	}
	validationBody, err := json.Marshal(validation)
	if err != nil {
		return nil, err
	}
	task, err := ParseOpenAIResponsesImageTask(validationBody)
	if err != nil {
		return nil, err
	}
	task.Model = model
	task.RequestModel = model
	task.Body = cloneOpenAIImageBytes(body)
	task.bodyHash = hashOpenAIImageBody(body)
	task.normalize()
	return task, nil
}

func planAccountTestOpenAIImageRoute(account *Account, task *OpenAIImageTask) (OpenAIImageRoutePlan, error) {
	if isOpenAIBackendImageRouteAccount(account) {
		prepared, err := prepareOpenAIImageBackendRoutePlanTask(task)
		if err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		task = prepared
	}
	forceBackend := account != nil && account.IsOpenAIOAuth() && account.ResolveOpenAIWebBackendRoute() == OpenAIWebBackendRoute
	// Seedream's Images adapter is account-capability based, including mapped
	// model aliases. Mixed chat capability must not select native Responses.
	seedream := account != nil && account.IsOpenAIApiKey() && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream)
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
		Task:                    task,
		ForceBackend:            forceBackend,
		Account:                 account,
		ResponsesImagesFallback: seedream,
	})
	if err == nil {
		if plan.Upstream == OpenAIImageProtocolBackend {
			// Validation must not replace the canonical task forwarded later:
			// the backend adapter still needs its original options and snapshots.
			_, err = PrepareOpenAIImageBackendRouteTask(task)
		}
		return plan, err
	}
	if task == nil || task.Downstream != OpenAIImageProtocolResponses || account == nil || !account.IsOpenAIApiKey() {
		return plan, err
	}
	plan, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
		Task:                    task,
		Account:                 account,
		ResponsesImagesFallback: true,
	})
	if err != nil && len(task.InputImageURLs) == 0 && account.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesEdits) && !account.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesGenerations) {
		return plan, fmt.Errorf("this account requires a reference image (images_edits only): %w", err)
	}
	return plan, err
}

// testOpenAIImageAPIKey tests OpenAI image generation using an API Key account.
func (s *AccountTestService) testOpenAIImageAPIKey(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string) error {
	authToken := account.GetOpenAIApiKey()
	if authToken == "" {
		return s.sendErrorAndEnd(c, "No API key available")
	}

	baseURL := account.GetOpenAIBaseURL()
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Invalid base URL: %s", err.Error()))
	}
	apiURL := buildOpenAIImagesURL(normalizedBaseURL, openAIImagesGenerationsEndpoint)

	// Set SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	s.sendEvent(c, TestEvent{Type: "test_start", Model: modelID})

	// GPT Image models return base64 images by default and reject response_format.
	payload := map[string]any{
		"model":  modelID,
		"prompt": prompt,
		"n":      1,
	}
	if size := account.OpenAIImageTestSize(); size != "" {
		payload["size"] = size
	}
	payloadBytes, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+authToken)

	// 账号级请求头覆写：测试请求与真实转发保持一致的最终头
	account.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(payloadBytes))

	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}

	var resp *http.Response
	if s.tlsFPProfileService == nil {
		resp, err = s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, nil)
	} else {
		resp, err = s.accountTestHTTPUpstream().DoWithTLS(req, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	}
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readAccountTestResponseBody(c, resp.Body)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to read response: %s", err.Error()))
	}

	if resp.StatusCode != http.StatusOK {
		return s.sendErrorAndEnd(c, fmt.Sprintf("API returned %d: %s", resp.StatusCode, string(body)))
	}

	return s.emitOpenAIImageTestEventsFromResponseBody(c, body)
}

func (s *AccountTestService) testOpenAIImageFireFly(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.startOpenAIImageTestStream(c, modelID)
	gateway := s.newOpenAIImageTestGateway()
	result, err := gateway.ForwardOpenAIImageToFireFly(ctx, account, &OpenAIImageTask{
		Downstream:     OpenAIImageProtocolImages,
		Model:          strings.TrimSpace(modelID),
		Prompt:         prompt,
		Endpoint:       openAIImagesGenerationsEndpoint,
		ResponseFormat: "b64_json",
		N:              1,
	}, "")
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	return s.emitOpenAIImageTestEventsFromResult(c, result)
}

// testOpenAIImageOAuth tests OpenAI image generation using an OAuth account.
func (s *AccountTestService) testOpenAIImageOAuth(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	credentialAccount, err := resolveCredentialAccount(ctx, s.accountRepo, account)
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to resolve account credentials")
	}
	switch credentialAccount.ResolveOpenAIImagesOAuthRoute() {
	case OpenAIImagesOAuthRouteResponses:
		return s.testOpenAIImageOAuthResponses(c, ctx, account, modelID, prompt)
	case OpenAIImagesOAuthRouteBackend:
		fallthrough
	default:
		return s.testOpenAIImageOAuthBackend(c, ctx, account, modelID, prompt)
	}
}

func (s *AccountTestService) testOpenAIImageOAuthBackend(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	credentialAccount := account
	if account.IsShadow() {
		resolved, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return s.sendErrorAndEnd(c, "Failed to resolve account credentials")
		}
		credentialAccount = resolved
	}
	if credentialAccount.GetOpenAIAccessToken() == "" && !credentialAccount.IsOpenAIAgentIdentity() {
		return s.sendErrorAndEnd(c, "No access token available")
	}

	s.startOpenAIImageTestStream(c, modelID)

	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesGenerationsEndpoint,
		Model:    strings.TrimSpace(modelID),
		Prompt:   prompt,
	}
	applyOpenAIImagesDefaults(parsed)

	backendRecorder := httptest.NewRecorder()
	backendCtx, _ := gin.CreateTestContext(backendRecorder)
	if c != nil && c.Request != nil {
		backendCtx.Request = c.Request.Clone(ctx)
	} else {
		backendCtx.Request = httptest.NewRequest(http.MethodPost, parsed.Endpoint, nil).WithContext(ctx)
	}

	gateway := s.newOpenAIImageTestGateway()
	if _, err := gateway.forwardOpenAIImagesOAuthBackend(ctx, backendCtx, account, parsed, ""); err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}

	return s.emitOpenAIImageTestEventsFromResponseBody(c, backendRecorder.Body.Bytes())
}

// OAuth 图片测试与正式转发共用 Codex Images / Responses 分流规则。
func (s *AccountTestService) testOpenAIImageOAuthResponses(c *gin.Context, ctx context.Context, account *Account, modelID, prompt string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	credentialAccount := account
	if account.IsShadow() {
		resolved, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return s.sendErrorAndEnd(c, "Failed to resolve account credentials")
		}
		credentialAccount = resolved
	}
	authToken := ""
	if !credentialAccount.IsOpenAIAgentIdentity() {
		authToken = credentialAccount.GetOpenAIAccessToken()
	}
	if authToken == "" && !credentialAccount.IsOpenAIAgentIdentity() {
		return s.sendErrorAndEnd(c, "No access token available")
	}

	s.startOpenAIImageTestStream(c, modelID)

	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesGenerationsEndpoint,
		Model:    strings.TrimSpace(modelID),
		Prompt:   prompt,
		Size:     account.OpenAIImageTestSize(),
	}
	parsed.ExplicitSize = parsed.Size != ""
	applyOpenAIImagesDefaults(parsed)

	upstreamModel := account.GetMappedModel(parsed.Model)
	direct := usesCodexDirectImages(upstreamModel) && !isOpenAIImagesForceResponses(ctx)
	responsesBody, targetURL, err := buildOpenAIImagesOAuthPayload(parsed, upstreamModel)
	if !direct {
		responsesBody, err = buildOpenAIImagesResponsesRequest(parsed, upstreamModel)
		targetURL = chatgptCodexURL
	}
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to build image request: %s", err.Error()))
	}

	if direct {
		s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("Calling Codex /images/generations; image model: %s\n", upstreamModel)})
	} else {
		s.sendEvent(c, TestEvent{Type: "content", Text: fmt.Sprintf("Calling Codex /responses image tool; driver: %s; image model: %s\n", openAIImagesResponsesMainModelValue(), upstreamModel)})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(responsesBody))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create request")
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	req.Host = "chatgpt.com"
	if credentialAccount.IsOpenAIAgentIdentity() {
		authHeaders, authErr := buildAgentIdentityAuthenticationHeaders(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, credentialAccount)
		if authErr != nil {
			return s.sendErrorAndEnd(c, "Failed to build Agent Identity authentication")
		}
		for key, values := range authHeaders {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	if direct {
		req.Header.Del("OpenAI-Beta")
		req.Header.Set("Accept", "application/json")
	}
	canonical := resolveCodexOutboundIdentity("")
	req.Header.Set("originator", canonical.originator)
	if customUA := strings.TrimSpace(credentialAccount.GetOpenAIUserAgent()); customUA != "" {
		req.Header.Set("User-Agent", customUA)
	} else {
		req.Header.Set("User-Agent", canonical.userAgent)
	}
	setOpenAIChatGPTAccountHeaders(req.Header, credentialAccount)
	// 与真实转发一致：账号级自定义 UA 同样作为管理员显式配置传入，否则测试用的身份
	// 与该账号真实出站的身份不是同一个（issue #3901 的配对不变式由收口保证）。
	enforceCodexIdentityHeadersWithUA(req.Header, credentialAccount.GetOpenAIUserAgent())

	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to resolve proxy: %s", err.Error()))
	}
	resp, err := s.doOpenAIAccountTestUpstream(req, proxyURL, account, false)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Image upstream request failed: %s", err.Error()))
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	if resp.StatusCode >= 400 {
		body, _ := readAccountTestResponseBody(c, resp.Body)
		if direct && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) {
			_ = resp.Body.Close()
			return s.testOpenAIImageOAuthResponses(c, withOpenAIImagesForceResponses(ctx), account, modelID, prompt)
		}
		body = redactAgentIdentitySensitiveBodyForAccount(ctx, s.accountRepo, credentialAccount, body)
		message := strings.TrimSpace(extractUpstreamErrorMessage(body))
		if message == "" {
			message = fmt.Sprintf("Image upstream returned %d", resp.StatusCode)
		}
		return s.sendErrorAndEnd(c, message)
	}

	body, err := readAccountTestResponseBody(c, resp.Body)
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to read image response: %s", err.Error()))
	}
	body = redactAgentIdentitySensitiveBodyForAccount(ctx, s.accountRepo, credentialAccount, body)

	var results []openAIResponsesImageResult
	if direct {
		results, err = parseCodexDirectImagesResponse(body)
	} else {
		if upstreamErr := extractOpenAIImagesUpstreamError(body); upstreamErr != nil {
			return s.sendErrorAndEnd(c, upstreamErr.clientMessage())
		}
		results, _, _, _, _, err = collectOpenAIImagesFromResponsesBody(body)
	}
	if err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to parse image response: %s", err.Error()))
	}
	if len(results) == 0 {
		if textErr := openAIImagesTextFallbackError(body); textErr != nil {
			return s.sendErrorAndEnd(c, textErr.clientMessage())
		}
		if direct {
			return s.sendErrorAndEnd(c, "No images returned from Codex Images API")
		}
		return s.sendErrorAndEnd(c, "No images returned from Codex Responses API")
	}

	for _, item := range results {
		if item.RevisedPrompt != "" {
			s.sendEvent(c, TestEvent{Type: "content", Text: item.RevisedPrompt})
		}
		mimeType := openAIImageOutputMIMEType(item.OutputFormat)
		s.sendEvent(c, TestEvent{
			Type:     "image",
			ImageURL: "data:" + mimeType + ";base64," + item.Result,
			MimeType: mimeType,
		})
	}

	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

type openAIImageTestResponse struct {
	Data         []openAIImageTestResponseItem `json:"data"`
	OutputFormat string                        `json:"output_format"`
}

type openAIImageTestResponseItem struct {
	B64JSON       string `json:"b64_json"`
	URL           string `json:"url"`
	RevisedPrompt string `json:"revised_prompt"`
	OutputFormat  string `json:"output_format"`
}

func (s *AccountTestService) startOpenAIImageTestStream(c *gin.Context, modelID string) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	s.sendEvent(c, TestEvent{Type: "test_start", Model: modelID})
}

func (s *AccountTestService) emitOpenAIImageTestEventsFromResult(c *gin.Context, result *OpenAIImageResult) error {
	if result == nil || len(result.Images) == 0 {
		return s.sendErrorAndEnd(c, "No images returned from API")
	}

	emitted := 0
	for _, item := range result.Images {
		if item.RevisedPrompt != "" {
			s.sendEvent(c, TestEvent{Type: "content", Text: item.RevisedPrompt})
		}

		imageURL := strings.TrimSpace(firstNonEmpty(item.PublicURL, item.URL))
		mimeType := strings.TrimSpace(item.MIMEType)
		if mimeType == "" {
			mimeType = openAIImageOutputMIMEType(item.OutputFormat)
		}
		if mimeType == "" {
			mimeType = "image/png"
		}
		if imageURL == "" {
			if strings.TrimSpace(item.B64JSON) == "" {
				continue
			}
			imageURL = "data:" + mimeType + ";base64," + item.B64JSON
		}

		s.sendEvent(c, TestEvent{
			Type:     "image",
			ImageURL: imageURL,
			MimeType: mimeType,
		})
		emitted++
	}
	if emitted == 0 {
		return s.sendErrorAndEnd(c, "No images returned from API")
	}

	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func (s *AccountTestService) emitOpenAIImageTestEventsFromResponseBody(c *gin.Context, body []byte) error {
	var result openAIImageTestResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return s.sendErrorAndEnd(c, fmt.Sprintf("Failed to parse response: %s", err.Error()))
	}
	if len(result.Data) == 0 {
		return s.sendErrorAndEnd(c, "No images returned from API")
	}

	emitted := 0
	for _, item := range result.Data {
		if item.RevisedPrompt != "" {
			s.sendEvent(c, TestEvent{Type: "content", Text: item.RevisedPrompt})
		}

		imageURL := strings.TrimSpace(item.URL)
		mimeType := openAIImageOutputMIMEType(firstNonEmpty(item.OutputFormat, result.OutputFormat))
		if imageURL == "" {
			if strings.TrimSpace(item.B64JSON) == "" {
				continue
			}
			imageURL = "data:" + mimeType + ";base64," + item.B64JSON
		} else if strings.HasPrefix(strings.ToLower(imageURL), "data:") {
			if rest := strings.TrimPrefix(imageURL, "data:"); rest != "" {
				if idx := strings.Index(rest, ";"); idx > 0 {
					mimeType = rest[:idx]
				}
			}
		}

		s.sendEvent(c, TestEvent{
			Type:     "image",
			ImageURL: imageURL,
			MimeType: mimeType,
		})
		emitted++
	}
	if emitted == 0 {
		return s.sendErrorAndEnd(c, "No images returned from API")
	}

	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

// buildOpenAIBackendAPIHeadersForTest builds ChatGPT backend API headers for test purposes.
// Replicates the logic from OpenAIGatewayService.buildOpenAIBackendAPIHeaders without
// requiring the full gateway service dependency.
func buildOpenAIBackendAPIHeadersForTest(ctx context.Context, account *Account, token string, repo AccountRepository) http.Header {
	// Ensure device and session IDs exist
	deviceID := account.GetOpenAIDeviceID()
	sessionID := account.GetOpenAISessionID()
	if deviceID == "" || sessionID == "" {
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
		if repo != nil {
			updateCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = repo.UpdateExtra(updateCtx, account.ID, updates)
		}
	}

	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+token)
	headers.Set("Accept", "application/json")
	headers.Set("Origin", "https://chatgpt.com")
	headers.Set("Referer", "https://chatgpt.com/")
	headers.Set("Sec-Fetch-Dest", "empty")
	headers.Set("Sec-Fetch-Mode", "cors")
	headers.Set("Sec-Fetch-Site", "same-origin")
	headers.Set("User-Agent", openAIImageBackendUserAgent)
	if customUA := strings.TrimSpace(account.GetOpenAIUserAgent()); customUA != "" {
		headers.Set("User-Agent", customUA)
	}
	if chatgptAccountID := strings.TrimSpace(account.GetChatGPTAccountID()); chatgptAccountID != "" {
		headers.Set("chatgpt-account-id", chatgptAccountID)
	}
	if deviceID != "" {
		headers.Set("oai-device-id", deviceID)
		headers.Set("Cookie", "oai-did="+deviceID)
	}
	if sessionID != "" {
		headers.Set("oai-session-id", sessionID)
	}
	return headers
}

// buildOpenAIImageTestConversationRequest creates a simplified image generation conversation request.
func openAITimezoneOffsetMinutes() int {
	_, offsetSeconds := time.Now().Zone()
	return offsetSeconds / 60
}

func openAITimezoneName() string {
	if name := strings.TrimSpace(time.Now().Location().String()); name != "" {
		return name
	}
	if name, _ := time.Now().Zone(); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return "UTC"
}

func buildOpenAIImageTestConversationRequest(prompt, parentMessageID string) map[string]any {
	promptText := strings.TrimSpace(prompt)
	if promptText == "" {
		promptText = "Generate an image."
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
	message := map[string]any{
		"id":     uuid.NewString(),
		"author": map[string]any{"role": "user"},
		"content": map[string]any{
			"content_type": "text",
			"parts":        []any{promptText},
		},
		"metadata":    metadata,
		"create_time": float64(time.Now().UnixMilli()) / 1000,
	}
	return map[string]any{
		"action":                   "next",
		"client_prepare_state":     "sent",
		"parent_message_id":        parentMessageID,
		"messages":                 []any{message},
		"model":                    "auto",
		"timezone_offset_min":      openAITimezoneOffsetMinutes(),
		"timezone":                 openAITimezoneName(),
		"conversation_mode":        map[string]any{"kind": "primary_assistant"},
		"system_hints":             []string{"picture_v2"},
		"supports_buffering":       true,
		"supported_encodings":      []string{"v1"},
		"client_contextual_info":   map[string]any{"app_name": "chatgpt.com"},
		"force_nulligen":           false,
		"force_paragen":            false,
		"force_paragen_model_slug": "",
		"force_rate_limit":         false,
		"websocket_request_id":     uuid.NewString(),
	}
}

func withAccountTestModelAudit(c *gin.Context, event TestEvent) TestEvent {
	if c.Request != nil {
		if audit, _ := c.Request.Context().Value(accountTestModelAuditKey{}).(*accountTestModelAudit); audit != nil {
			audit.mu.Lock()
			defer audit.mu.Unlock()
			event.RequestedModel = audit.requested
			event.UpstreamModel = audit.sent
			event.UpstreamResponseModel = audit.observer.Model()
			if audit.sent != "" {
				event.UpstreamModelMismatch = upstreamModelMismatch(audit.platform, audit.sent, event.UpstreamResponseModel)
			}
		}
	}
	return event
}

// sendEvent sends a SSE event to the client
func (s *AccountTestService) sendEvent(c *gin.Context, event TestEvent) {
	event = withAccountTestImageByteSize(event)
	event = withAccountTestModelAudit(c, event)
	if event.Type == "test_complete" || (event.Type == "error" && event.Error == "") {
		if previous, ok := c.Get(accountTestLastErrorKey); ok {
			failure := previous.(TestEvent)
			event.Success, event.Error = false, failure.Error
			if event.Type == "test_complete" || event.Code == "" {
				event.Code = failure.Code
			}
		}
	}
	if event.Error != "" {
		if event.Code == "" {
			event.Code, _ = safeAccountTestError(event.Error)
		}
	}
	event = withAccountTestDiagnostics(c, event)
	event = withAccountTestAttachmentPrivacy(c, event)
	if c.Request != nil {
		if consume, _ := c.Request.Context().Value(intelligenceTextEventKey{}).(func(TestEvent)); consume != nil {
			consume(event)
			return
		}
	}
	if event.Type == "error" {
		c.Set(accountTestLastErrorKey, event)
	}
	if event.Type == "test_complete" {
		if suppress, ok := c.Get(accountTestSuppressCompletionContextKey); ok {
			if suppressCompletion, _ := suppress.(bool); suppressCompletion {
				return
			}
		}
	}
	eventJSON, _ := json.Marshal(event)
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", eventJSON); err != nil {
		log.Printf("failed to write SSE event")
		return
	}
	c.Writer.Flush()
}

func (s *AccountTestService) sendAccountTestRequestError(c *gin.Context, message string) error {
	if c.GetBool(accountTestHasAttachmentsKey) {
		message = "request_failed"
	}
	return s.sendErrorAndEnd(c, message)
}

// sendErrorAndEnd sends an error event and ends the stream
func (s *AccountTestService) sendErrorAndEnd(c *gin.Context, errorMsg string) error {
	code, safeMessage := safeAccountTestError(errorMsg)
	if _, structured := accountTestSafeErrors[errorMsg]; structured {
		errorMsg = safeMessage
	}
	return s.sendAccountTestError(c, code, errorMsg)
}

func (s *AccountTestService) sendAccountTestError(c *gin.Context, code, message string) error {
	logMessage := message
	if c.GetBool(accountTestHasAttachmentsKey) {
		_, logMessage = safeAccountTestError(message)
	}
	logAccountTestError(c, sanitizeAccountTestLog(c, logMessage))
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Code: code, Error: message})
	event = withAccountTestAttachmentPrivacy(c, event)
	s.sendEvent(c, event)
	return errors.New(event.Error)
}

// RunTestBackground executes an account test in-memory (no real HTTP client),
// capturing SSE output via httptest.NewRecorder, then parses the result.
func (s *AccountTestService) RunTestBackground(ctx context.Context, accountID int64, modelID string) (*ScheduledTestResult, error) {
	startedAt := time.Now()

	w := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(w)
	ginCtx.Request = (&http.Request{}).WithContext(ctx)
	ginCtx.Set(accountTestBackgroundKey, true)

	testErr := s.TestAccountConnection(ginCtx, accountID, modelID, "", AccountTestModeDefault)

	finishedAt := time.Now()
	body := w.Body.String()
	responseText, errMsg := parseTestSSEOutput(body)

	status := "success"
	if testErr != nil || errMsg != "" {
		status = "failed"
		if errMsg == "" && testErr != nil {
			errMsg = testErr.Error()
		}
	}

	return &ScheduledTestResult{
		Status:       status,
		ResponseText: responseText,
		ErrorMessage: sanitizeAccountTestLog(ginCtx, errMsg),
		LatencyMs:    finishedAt.Sub(startedAt).Milliseconds(),
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
	}, nil
}

// parseTestSSEOutput extracts response text and error message from captured SSE output.
func parseTestSSEOutput(body string) (responseText, errMsg string) {
	var texts []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		jsonStr := strings.TrimPrefix(line, "data: ")
		var event TestEvent
		if err := json.Unmarshal([]byte(jsonStr), &event); err != nil {
			continue
		}
		switch event.Type {
		case "content":
			if event.Text != "" {
				texts = append(texts, event.Text)
			}
		case "error":
			errMsg = event.Error
		}
	}
	responseText = strings.Join(texts, "")
	return
}
