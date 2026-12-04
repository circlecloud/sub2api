package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func (s *AccountTestService) siwcTestTokenProvider() *OpenAITokenProvider {
	if s == nil {
		return nil
	}
	if s.openAITokenProvider != nil {
		return s.openAITokenProvider
	}
	if s.openaiGatewayService != nil {
		return s.openaiGatewayService.openAITokenProvider
	}
	return nil
}

func (s *AccountTestService) siwcModelSettings() *SettingService {
	if s.settingService == nil && s.openaiGatewayService != nil {
		return s.openaiGatewayService.settingService
	}
	return s.settingService
}

func (s *AccountTestService) siwcModelRepo() AccountRepository {
	if s.accountRepo == nil {
		if provider := s.siwcTestTokenProvider(); provider != nil {
			return provider.accountRepo
		}
	}
	return s.accountRepo
}

// Account tests share the configured model boundary with ordinary inference.
func (s *AccountTestService) prepareSIWCTestAuth(ctx context.Context, account *Account, requested string) (*OpenAISiwcAuthSnapshot, string, string, error) {
	if err := ValidateOpenAISiwcInferenceAccount(account); err != nil {
		return nil, "", "", err
	}
	provider := s.siwcTestTokenProvider()
	if provider == nil {
		return nil, "", "", errors.New("SIWC account test authentication is unavailable")
	}
	snapshot, err := provider.GetSIWCAuthSnapshotForExpected(ctx, account)
	if err != nil {
		return nil, "", "", err
	}
	fresh, parent, err := provider.revalidateSIWCAuthSnapshot(ctx, snapshot, false)
	if err != nil {
		return nil, "", "", err
	}
	mapping := fresh.GetModelMapping()
	upstream := s.siwcModelSettings().SIWCModelIDsForPlan(ctx, parent.GetOpenAIPlanType())
	requested = strings.TrimSpace(requested)
	if requested == "" {
		models := siwcPublicModelIDs(mapping, upstream)
		if len(models) == 0 {
			return nil, "", "", &OpenAISiwcProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "OPENAI_SIWC_MODEL_UNAVAILABLE", Param: "model", Message: "SIWC account has no configured test model"}
		}
		requested = models[0]
	}
	model, err := siwcMappedModel(mapping, upstream, requested)
	if err != nil {
		return nil, "", "", err
	}
	return snapshot, model, requested, nil
}

// Revalidate the credential and configured model before every probe dispatch.
func (s *AccountTestService) revalidateSIWCProbeAccount(ctx context.Context, snapshot *OpenAISiwcAuthSnapshot, requested, model string) (*Account, error) {
	settings := s.siwcModelSettings()
	modelCtx := withLoadedSIWCModelSettings(ctx, settings)
	fresh, parent, err := s.siwcTestTokenProvider().revalidateSIWCAuthSnapshot(ctx, snapshot, false)
	if err != nil {
		return nil, err
	}
	upstream := settings.SIWCModelIDsForPlan(modelCtx, parent.GetOpenAIPlanType())
	actual, err := siwcMappedModel(fresh.GetModelMapping(), upstream, requested)
	if err != nil || actual != model {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_SIWC_MODEL_CHANGED", "SIWC model configuration changed; restart the test")
	}
	return fresh, nil
}

func newSIWCTestRequest(ctx context.Context, token string, raw []byte, inbound http.Header) (*http.Request, error) {
	return NewOpenAISiwcRequest(ctx, token, raw, inbound, OpenAISiwcInternalRequest)
}

func (s *AccountTestService) sendSIWCTestError(c *gin.Context, err error) error {
	code := infraerrors.Reason(err)
	var protocol *OpenAISiwcProtocolError
	if errors.As(err, &protocol) {
		code = protocol.Code
		if code == "" {
			code = protocol.Type
		}
	}
	if code == "" {
		code = "OPENAI_SIWC_TEST_FAILED"
	}
	return s.sendAccountTestError(c, code, err.Error())
}

func (s *AccountTestService) testOpenAISiwcAccountConnection(c *gin.Context, account *Account, requested, prompt, mode string, options AccountTestOptions) error {
	if mode != AccountTestModeDefault {
		return s.sendSIWCTestError(c, &OpenAISiwcProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "subscription_sharing_unsupported_capability", Param: "mode", Message: "SIWC account tests support text Responses only"})
	}
	if isOpenAIImageAnimatedOrVectorFormat(options.OutputFormat) || options.FrameCount != nil || options.FrameDurationMS != nil || options.SVG != nil {
		return s.sendSIWCTestError(c, &OpenAISiwcProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "subscription_sharing_unsupported_capability", Param: "output_format", Message: "SIWC account tests do not support image generation options"})
	}
	if err := ValidateOpenAISiwcInferenceAccount(account); err != nil {
		return s.sendSIWCTestError(c, err)
	}
	if s.siwcTestTokenProvider() == nil {
		return s.sendSIWCTestError(c, errors.New("SIWC account test authentication is unavailable"))
	}
	ctx, releaseProxy, err := beginSIWCProxyRequest(c.Request.Context(), s.proxyResolver, nil, account)
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	defer releaseProxy()
	snapshot, model, selected, err := s.prepareSIWCTestAuth(ctx, account, requested)
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	input, err := prepareAccountTestTextInput(prompt, options)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	raw, err := json.Marshal(map[string]any{"model": model, "input": input.ResponsesInput("hi"), "stream": true, "store": false})
	if err == nil {
		raw, err = NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
	}
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	// Catalog and refresh traffic have independent budgets. Only inference is a
	// physical probe request, and its transport cannot retry behind the caller.
	if !proberequest.Enabled(ctx) {
		ctx, _ = proberequest.WithBudget(ctx, 1)
	}
	req, err := newSIWCTestRequest(ctx, snapshot.AccessToken, raw, c.Request.Header)
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	proxy, err := s.prepareOpenAIAccountTestRequest(req, snapshot.Account)
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	fresh, err := s.revalidateSIWCProbeAccount(ctx, snapshot, selected, model)
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	if s.httpUpstream == nil {
		return s.sendSIWCTestError(c, errors.New("SIWC account test transport is unavailable"))
	}
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	s.sendEvent(c, TestEvent{Type: "test_start", Model: model})
	rememberAccountTestSecrets(c, req, proxy)
	// SIWC always uses the public HTTP transport. Its bearer must never enter a
	// Codex OAuth plugin or account-health recovery path.
	response, err := s.accountTestHTTPUpstream().DoWithTLS(req, proxy, fresh.ID, fresh.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(fresh))
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err))
	}
	if response == nil || response.Body == nil {
		return s.sendSIWCTestError(c, errors.New("SIWC upstream response body is missing"))
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		body, _ := readAccountTestResponseBody(c, response.Body)
		return s.sendSIWCTestError(c, ParseOpenAISiwcError(response.StatusCode, body, response.Header))
	}
	if err := ValidateOpenAISiwcSSEContentType(response.Header); err != nil {
		return s.sendSIWCTestError(c, err)
	}
	limit := resolveUpstreamResponseReadLimit(s.cfg)
	bounded := &io.LimitedReader{R: response.Body, N: limit + 1}
	stopRead := context.AfterFunc(ctx, func() { _ = response.Body.Close() })
	defer stopRead()
	var parts accountTestResponseText
	terminal, err := ReadOpenAISiwcSSE(ctx, bounded, int(limit), func(payload []byte) error {
		event := gjson.ParseBytes(payload)
		if strings.Contains(event.Get("type").String(), "reasoning") {
			return nil
		}
		parts.consume(event, func(text string) { s.sendEvent(c, TestEvent{Type: "content", Text: text}) })
		return nil
	})
	if err != nil {
		return s.sendSIWCTestError(c, err)
	}
	if bounded.N <= 0 {
		return s.sendSIWCTestError(c, errors.New("SIWC account test response exceeded the read limit"))
	}
	if strings.TrimSpace(siwcCompletedAssistantText(terminal)) == "" {
		return s.sendAccountTestError(c, "missing_text", "SIWC account test completed without assistant text")
	}
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

func siwcCompletedAssistantText(payload []byte) string {
	var text strings.Builder
	for _, item := range gjson.GetBytes(payload, "response.output").Array() {
		if item.Get("type").String() != "message" || item.Get("role").String() != "assistant" {
			continue
		}
		if status := item.Get("status").String(); status != "" && status != "completed" {
			continue
		}
		for _, part := range item.Get("content").Array() {
			if part.Get("type").String() == "output_text" && part.Get("text").Type == gjson.String {
				text.WriteString(part.Get("text").String())
			}
		}
	}
	return text.String()
}
