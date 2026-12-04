package service

import (
	"context"
	"maps"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const intelligenceTextMaxTokens = 8192

type intelligenceTextEventKey struct{}

func accountTestOutputTokens(opts AccountTestOptions, fallback int) int {
	if opts.maxOutputTokens > 0 {
		return opts.maxOutputTokens
	}
	return fallback
}

// Keep the existing OpenAI/Excel sampling transport; other accounts reuse their
// ordinary connection-test authentication and protocol routing.
func intelligenceUsesNativeOpenAIProbe(account *Account) bool {
	return account != nil && account.Platform == PlatformOpenAI && !account.IsOpenAIAgentIdentity() &&
		(account.IsOpenAIOAuth() || account.Type == AccountTypeAPIKey) &&
		(!account.IsShadow() || account.IsBasispointsExcelShadow() || account.IsSIWCShadow())
}

func (s *AccountTestService) intelligenceAccountRuntimeBlocked(ctx context.Context, account *Account, model string, compact bool) bool {
	if account != nil && account.Platform != PlatformOpenAI && account.isModelRateLimitedWithContext(ctx, model) {
		return true
	}
	if s != nil && s.openaiGatewayService != nil && intelligencePrivateHealthProbe(ctx) {
		gateway := s.openaiGatewayService
		if account == nil || account.isModelRateLimitedWithContext(ctx, model) {
			return true
		}
		// This private health view must never clear the business runtime cache.
		snapshot := gateway.peekOpenAIAccountRuntimeBlock(account)
		if snapshot.blocked && snapshot.nonIntelligenceUntil.After(time.Now()) {
			return true
		}
		return gateway.isOpenAIAccountModelRuntimeBlocked(account, model)
	}
	return s != nil && s.openaiGatewayService != nil && s.openaiGatewayService.isOpenAIAccountRequestRuntimeBlocked(account, model, compact)
}

// Fingerprint probes use the lowest available thinking level. A tiered route is
// only a compatibility fallback; explicit aliases and suffixed requests stay intact.
func resolveIntelligenceGeminiThinkingVariant(account *Account, model string) (string, bool) {
	return resolveGeminiThinkingVariantInOrder(account, model, []string{"minimal", "low", "medium", "high", "xhigh", "max", "tiered"})
}

// Resolve account aliases once, then apply only IDE wire normalization. Both
// target identity and sampling use this result from the same catalog snapshot.
func resolveIntelligenceAntigravityRoute(account *Account, requested string) antigravityIDEResolvedRoute {
	logical, variant := resolveIntelligenceGeminiThinkingVariant(account, requested)
	if !variant {
		logical = mapAntigravityModel(account, requested)
	}
	route := antigravityIDEResolvedRoute{account: account, accountID: account.ID, requestedModel: requested, logicalModel: logical, physicalModel: logical}
	if account.UsesAntigravityIDE() && logical != "" {
		route.logicalModel = antigravityide.NormalizeModelID(logical)
		route.physicalModel = antigravityide.PhysicalModelID(route.logicalModel)
	}
	return route
}

func intelligenceUpstreamModel(account *Account, model string, compact bool) string {
	if account == nil {
		return ""
	}
	if account.IsOpenAISiwc() {
		return account.GetMappedModel(model)
	}
	if account.Platform == PlatformOpenAI {
		return resolveOpenAIAccountUpstreamModelForRequest(account, model, compact)
	}
	if account.Platform == PlatformAntigravity {
		return resolveIntelligenceAntigravityRoute(account, model).physicalModel
	}
	if account.IsBedrock() {
		if resolved, ok := ResolveBedrockModelID(account, model); ok {
			return resolved
		}
	}
	return account.GetMappedModel(model)
}

// Media generation and embedding endpoints cannot provide numeric text samples.
// Guard both the picker model and its mapped upstream before any paid request.
func intelligenceTextModelUnsupported(account *Account, models ...string) string {
	if account != nil && account.IsOpenAISiwc() {
		// Public SIWC catalog admission owns model capability. Request aliases
		// cannot turn a directory-approved text request into a media endpoint.
		return ""
	}
	if account != nil && account.IsOpenAIFireFly() {
		return "unsupported_model"
	}
	for _, model := range models {
		if isOpenAIImageGenerationModel(model) || isGeminiImageOutputModel(model) ||
			isSeedreamImageModel(model) || isGrokImageGenerationModel(model) || isGrokVideoGenerationModel(model) {
			return "unsupported_model"
		}
		model = strings.ToLower(strings.TrimSpace(model))
		if strings.Contains(model, "embedding") || strings.Contains(model, "-tts") ||
			strings.Contains(model, "-stt") || strings.Contains(model, "-realtime") ||
			strings.HasPrefix(model, "tts-") || strings.HasPrefix(model, "whisper-") ||
			strings.HasPrefix(model, "imagen-") || strings.HasPrefix(model, "veo-") {
			return "unsupported_model"
		}
	}
	return ""
}

func (s *AccountTestService) sampleIntelligenceAccountText(ctx context.Context, account *Account, model, prompt string, observed *intelligenceResponse) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	options := AccountTestOptions{accountSnapshot: account, maxOutputTokens: intelligenceTextMaxTokens, requireCompleteResponse: true}
	if account.UsesAntigravityIDE() {
		route := resolveIntelligenceAntigravityRoute(account, model)
		options.antigravityIDERoute = &route
	} else if account.Platform == PlatformAntigravity {
		if variant, ok := resolveIntelligenceGeminiThinkingVariant(account, model); ok {
			// Pin the existing gateway's directory-selected route for the connection-test adapter.
			mapping := maps.Clone(account.GetModelMapping())
			mapping[model] = variant
			account = intelligenceSnapshotAccount(account)
			account.antigravityResolvedModelMapping = mapping
		}
	}
	consume := func(event TestEvent) {
		if observed.stopped || observed.failure != "" {
			return
		}
		if event.UpstreamResponseModel != "" {
			observed.responseModel = event.UpstreamResponseModel
		}
		switch event.Type {
		case "content":
			if observed.text.Len()+len(event.Text) > 256<<10 {
				observed.failure = "output_budget_exceeded"
				cancel()
				return
			}
			observed.text.WriteString(event.Text)
			observed.preview.WriteString(event.Text)
			observed.progress()
			if observed.onDelta != nil && observed.onDelta(event.Text) != nil {
				observed.failure = "cancelled"
				cancel()
				return
			}
			observed.observeNumbers(false)
			if observed.targetStopped {
				cancel()
			}
		case "test_complete":
			observed.complete = event.Success && event.Error == ""
			if !observed.complete {
				observed.failure = "request_failed"
			}
		case "error":
			observed.failure = "request_failed"
			if strings.HasPrefix(event.Error, "No API key") || strings.HasPrefix(event.Error, "No access token") {
				observed.failure = "credentials_unavailable"
			} else if event.UpstreamStatusCode > 0 && (event.UpstreamStatusCode < 200 || event.UpstreamStatusCode >= 300) {
				observed.failure = intelligenceHTTPFailureReason(event.UpstreamStatusCode)
			} else if event.Code != "" && event.Code != "unknown_error" {
				observed.failure = event.Code
			}
		}
	}
	ctx = context.WithValue(ctx, intelligenceTextEventKey{}, consume)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/internal/intelligence", nil).WithContext(ctx)
	c.Set(accountTestBackgroundKey, true)
	options.accountSnapshot = account
	err := s.TestAccountConnection(c, account.ID, model, prompt, AccountTestModeDefault, options)
	if requestBudget := proberequest.FromContext(ctx); requestBudget != nil {
		status, headers := requestBudget.LastResponse()
		observed.httpStatus, observed.retryAfter = status, headers.Get("Retry-After")
		if status > 0 && (status < 200 || status >= 300) {
			observed.failure = intelligenceHTTPFailureReason(status)
		}
	}
	if diagnostics, _ := c.Request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); diagnostics != nil && observed.httpStatus > 0 && (observed.httpStatus < 200 || observed.httpStatus >= 300) {
		diagnostics.mu.Lock()
		var body string
		if current := diagnostics.current; current != nil && current.status == observed.httpStatus {
			body = string(current.body)
		}
		diagnostics.mu.Unlock()
		intelligenceTextErrorUsage(body, &observed.usage)
	}
	if audit, _ := c.Request.Context().Value(accountTestModelAuditKey{}).(*accountTestModelAudit); audit != nil {
		audit.mu.Lock()
		if audit.usage != (IntelligenceUsage{}) || observed.usage == (IntelligenceUsage{}) {
			observed.usage = audit.usage
		}
		audit.mu.Unlock()
	}
	if err != nil && !observed.targetStopped && observed.failure == "" {
		observed.failure = "request_failed"
	}
}

func intelligenceHTTPFailureReason(status int) string {
	return "http_" + strconv.Itoa(status)
}

func intelligenceTextErrorUsage(body string, usage *IntelligenceUsage) {
	if gjson.Valid(body) {
		intelligenceTextUsage([]byte(body), usage)
		return
	}
	var parser accountTestSSEFrameParser
	for _, line := range strings.Split(body, "\n") {
		if frame, ready := parser.AddLine(strings.TrimSuffix(line, "\r")); ready {
			intelligenceTextUsage([]byte(frame.Data), usage)
		}
	}
	if frame, ready := parser.Finish(); ready {
		intelligenceTextUsage([]byte(frame.Data), usage)
	}
}

// Use provider-reported counters only. Absent counters remain unknown and do not
// produce a made-up cost estimate.
func intelligenceTextUsage(payload []byte, usage *IntelligenceUsage) {
	root := gjson.ParseBytes(payload)
	for _, path := range []string{"usage", "message.usage", "response.usage", "usageMetadata", "response.usageMetadata"} {
		u := root.Get(path)
		if !u.Exists() {
			continue
		}
		for _, key := range []string{"input_tokens", "prompt_tokens", "promptTokenCount"} {
			if n := u.Get(key); n.Exists() {
				usage.InputTokens = n.Int()
			}
		}
		for _, key := range []string{"output_tokens", "completion_tokens", "candidatesTokenCount"} {
			if n := u.Get(key); n.Exists() {
				usage.OutputTokens = n.Int()
			}
		}
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
		for _, key := range []string{"total_tokens", "totalTokenCount"} {
			if n := u.Get(key); n.Exists() {
				usage.TotalTokens = n.Int()
			}
		}
	}
}
