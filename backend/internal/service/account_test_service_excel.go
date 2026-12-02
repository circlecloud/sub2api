package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// A private context capability installed only by the admin account test flow.
// Image bytes stay request-scoped and never enter diagnostics or ordinary APIs.
type excelCollagePreviewKey struct{}

// Connection tests may probe recoverable runtime failures, like ordinary accounts.
type excelConnectionTestKey struct{}

func (s *AccountTestService) excelAccountTestRateLimitService() *RateLimitService {
	if s.rateLimitService != nil {
		return s.rateLimitService
	}
	if s.openaiGatewayService != nil {
		return s.openaiGatewayService.rateLimitService
	}
	return nil
}

// testExcelAccountConnection probes product entitlement without Codex identity or State.
func (s *AccountTestService) testExcelAccountConnection(c *gin.Context, account *Account, modelID, prompt, mode string, opts ...AccountTestOptions) error {
	mode = normalizeAccountTestMode(mode)
	ctx, cancelRequest := context.WithCancel(context.WithValue(withExcelIdentity(c.Request.Context(), c), excelConnectionTestKey{}, true))
	defer cancelRequest()
	settings := excelRequestSettings(ctx, s.settingService, account)
	if settings.ConfigUnavailable {
		return s.sendAccountTestError(c, "configuration_error", "Excel configuration is temporarily unavailable")
	}
	parent, err := resolveCredentialAccount(ctx, s.accountRepo, account)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if reason := excelShadowParentBlockReason(parent); reason != "" {
		return s.sendErrorAndEnd(c, reason)
	}
	// A probe can recover the shadow's ordinary temporary state after success.
	account, err = ComposeExcelShadowRuntimeAccount(account, parent)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if mode == AccountTestModeCompact {
		return s.sendErrorAndEnd(c, "Excel does not support compact connection tests")
	}
	account = withExcelModelDefaults(account, settings)
	if mode == AccountTestModeImage || mode == AccountTestModeImageResponses {
		account = freezeExcelRequestSettings(account, settings)
		if strings.TrimSpace(modelID) == "" {
			modelID = "gpt-image-2"
		}
		downstream := OpenAIImageProtocolImages
		if mode == AccountTestModeImageResponses {
			downstream = OpenAIImageProtocolResponses
		}
		ctx = context.WithValue(ctx, excelCollagePreviewKey{}, func(upload OpenAIImagesUpload) {
			if ctx.Err() != nil || len(upload.Data) == 0 || int64(len(upload.Data)) > excelUploadMaxBytes {
				return
			}
			s.sendEvent(c, TestEvent{Type: "reference_collage", ImageURL: "data:" + upload.ContentType + ";base64," + base64.StdEncoding.EncodeToString(upload.Data)})
		})
		return s.testOpenAIImageByDownstreamWithIntro(c, ctx, account, modelID, prompt, downstream, false, opts...)
	}
	// Choose deterministically from the same effective mapping used by forwarding.
	if strings.TrimSpace(modelID) == "" {
		keys := make([]string, 0, len(excelEffectiveModelMapping(account)))
		for key := range excelEffectiveModelMapping(account) {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, candidate := range keys {
			if _, err := resolveExcelUpstreamModel(account, candidate); err == nil {
				modelID = candidate
				break
			}
		}
	}
	if _, err := resolveExcelUpstreamModel(account, modelID); err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	token := parent.GetOpenAIAccessToken()
	if s.openAITokenProvider != nil {
		token, err = s.openAITokenProvider.GetAccessToken(ctx, parent)
		if err != nil {
			return s.sendErrorAndEnd(c, "Excel authorization could not be refreshed")
		}
	}
	if token == "" {
		return s.sendErrorAndEnd(c, "No access token available")
	}
	ctx = withExcelErrorRedactor(ctx, excelNativeErrorRedactor(token, c.Request.Header))
	ctx = withExcelErrorRedactor(ctx, excelRequestErrorRedactor(ctx, c, parent, account))
	var options AccountTestOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	input, err := prepareAccountTestTextInput(prompt, options)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	raw := map[string]any{"model": modelID, "input": input.Text("Reply briefly with OK.")}
	if len(input.Images) > 0 || len(input.TextFiles) > 0 {
		raw["input"] = input.ResponsesInput("Reply briefly with OK.")
	}
	body, err := json.Marshal(raw)
	if err != nil || decodeExcelToolJSON(body, &raw) != nil {
		return s.sendErrorAndEnd(c, "Failed to create Excel request")
	}
	// Keep the original multimodal input for identity. Prevalidation must finish
	// before uploading, and uploaded file IDs must never become session identity.
	identityInput := raw["input"]
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	normalized, err := normalizeExcelResponsesBodyPrepared(ctx, account, body, identityInput, true, prepared, settings)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	req, err := http.NewRequestWithContext(WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI)), http.MethodPost, basispointsExcelResponsesURL, bytes.NewReader(normalized))
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to create Excel request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	applyExcelProductHeaders(req.Header, parent)
	if userAgent := parent.GetOpenAIUserAgent(); userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header, headerOverrideBodyModel(normalized))
	pinExcelCredentialHeaders(req.Header, parent, "Bearer "+token)
	if _, pooled := account.EffectiveProxyPoolConfig(); pooled {
		_, acquired, release, err := s.proxyResolver.PrepareAccountProxyPoolRequest(ctx, account)
		if release != nil {
			defer release()
		}
		if err != nil || !acquired {
			return s.sendErrorAndEnd(c, "Excel proxy pool has no available request slot")
		}
	}
	proxy, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, req.URL.String())
	if err != nil {
		return s.sendErrorAndEnd(c, "Failed to resolve Excel proxy")
	}
	rememberAccountTestSecrets(c, req, proxy)
	do := func(request *http.Request) (*http.Response, error) {
		request = request.WithContext(WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(request.Context(), HTTPUpstreamProfileOpenAI)))
		return s.accountTestHTTPUpstream().DoWithTLS(request, proxy, parent.ID, parent.Concurrency, nil)
	}
	if len(input.Images) > 0 {
		rewritten, rewriteErr := s.newOpenAIImageTestGateway().excelPictureProcessor().Rewrite(ctx, raw, parent.ID, req.Header, do, excelPictureOptions{})
		if rewriteErr != nil {
			return s.sendErrorAndEnd(c, "Excel image attachment upload failed")
		}
		if len(rewritten.Degraded) > 0 {
			return s.sendErrorAndEnd(c, "Excel image attachment could not be sent: "+rewritten.Degraded[0].Reason)
		}
		if !rewritten.HasPictures() {
			return s.sendErrorAndEnd(c, "Excel image attachments were not preserved")
		}
		body, err = json.Marshal(rewritten.Body)
		if err != nil {
			return s.sendErrorAndEnd(c, "Failed to create Excel request")
		}
		normalized, err = normalizeExcelResponsesBodyPrepared(ctx, account, body, identityInput, true, prepared, settings)
		if err != nil {
			return s.sendErrorAndEnd(c, err.Error())
		}
		req.Body = io.NopCloser(bytes.NewReader(normalized))
		req.ContentLength = int64(len(normalized))
		req.GetBody = nil
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	s.sendEvent(c, TestEvent{Type: "test_start", Model: modelID})
	resp, err := do(req)
	if err != nil {
		return s.sendAccountTestRequestError(c, fmt.Sprintf("Request failed: %s", err))
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		failure, _ := readAccountTestResponseBody(c, resp.Body)
		if s.rateLimitService != nil {
			upstreamModel, _ := resolveExcelUpstreamModel(account, modelID)
			s.rateLimitService.handleExcelUpstreamError(ctx, account, parent, resp.StatusCode, resp.Header, failure, upstreamModel)
		} else if resp.StatusCode == http.StatusTooManyRequests {
			fallback := s.excelAccountTestRateLimitService()
			fallback.handleExcelUpstreamError(ctx, account, parent, resp.StatusCode, resp.Header, failure, "")
		} else if excelSharedHTTPFailure(resp.StatusCode, failure) {
			s.handleOpenAITestFailure(ctx, parent, resp.StatusCode, resp.Header, failure)
		}
		return s.sendErrorAndEnd(c, accountTestHTTPError("Excel upstream HTTP", resp.StatusCode, failure))
	}
	scope, _, _, _ := excelSessionScope(ctx, account, raw, identityInput)
	original := &accountTestErrorBody{ReadCloser: resp.Body, limit: resolveUpstreamResponseReadLimit(s.cfg)}
	streamOptions := prepared.options
	streamOptions.blockUpstreamIDE = s.settingService != nil && s.settingService.IsIDEExtensionUpstreamEventsBlocked(ctx)
	adapted := newExcelStreamBodyWithOptions(ctx, original, prepared.catalog, scope, 15*time.Second, false, streamOptions)
	defer func() {
		_ = adapted.Close()
		<-adapted.done
		adapted.state.mu.Lock()
		failure := adapted.state.finalHTTPError
		quota := cloneExcelObject(adapted.state.quotaDetail)
		adapted.state.mu.Unlock()
		limiter := s.excelAccountTestRateLimitService()
		stateCtx, cancel := openAIAccountStateContext(ctx)
		defer cancel()
		if failure != nil {
			limiter.handleExcelUpstreamError(stateCtx, account, parent, failure.status, failure.headers, failure.body, modelID)
		} else if quota != nil {
			body, _ := json.Marshal(map[string]any{"error": quota})
			_, response, _, _ := adapted.state.snapshot()
			headers := resp.Header.Clone()
			if headers == nil {
				headers = make(http.Header)
			}
			for key, values := range excelSafeRetryHeaders(response) {
				headers[key] = values
			}
			limiter.handleExcelTextQuota(stateCtx, account, parent, headers, body)
		}
	}()
	frames := make(chan excelSSEFrame)
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go readExcelSSEFrames(readCtx, adapted, frames)
	for frame := range frames {
		if frame.err != nil {
			if code, message := original.failure(); code != "" {
				return s.sendAccountTestError(c, code, message)
			}
			return s.sendErrorAndEnd(c, fmt.Sprintf("Stream read error: Excel: %s", frame.err))
		}
		var event map[string]any
		if json.Unmarshal([]byte(frame.data), &event) != nil {
			continue
		}
		if _, reason := accountTestResponseTerminal([]byte(frame.data)); reason != "" {
			if code, message := original.failure(); code != "" {
				return s.sendAccountTestError(c, code, message)
			}
			message := accountTestSafeErrors[reason]
			if detail := accountTestUpstreamDetail([]byte(frame.data)); detail != "" {
				message += ": " + detail
			}
			return s.sendAccountTestError(c, reason, message)
		}
		if event["type"] == "response.output_text.delta" {
			text, _ := event["delta"].(string)
			s.sendEvent(c, TestEvent{Type: "content", Text: text})
		}
	}
	<-adapted.done
	terminal, _, usage, streamErr := adapted.state.snapshot()
	if streamErr != nil || terminal != "response.completed" || !excelUsagePresent(usage) {
		if code, message := original.failure(); code != "" {
			return s.sendAccountTestError(c, code, message)
		}
		return s.sendErrorAndEnd(c, "Excel response did not complete with measured usage")
	}
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}
