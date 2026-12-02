package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/imroc/req/v3"
	"go.uber.org/zap"
)

// All recovery below reads the same conversation using this request's remaining
// context budget. Only a complete, ordinary text turn permits one continuation.
func (s *OpenAIGatewayService) executeOpenAIImageBackendConversation(
	ctx context.Context, c *gin.Context, account *Account, parsed *OpenAIImagesRequest,
	client *req.Client, headers, conversationHeaders http.Header, payload map[string]any,
	inputFileIDs map[string]struct{}, upstreamModel string, expectedImages int,
	timing openAIImageBackendTimingOptions, errorBodyReadLimit int64,
) (result *openAIImageBackendExecutionResult, err error) {
	e := openAIImageBackendEvidenceFromContext(ctx)
	if e == nil {
		e = &openAIImageBackendEvidence{Submission: openAIImageBackendNotStarted, StartedAt: time.Now()}
		ctx = context.WithValue(ctx, openAIImageBackendEvidenceContextKey{}, e)
	}
	e.InputFileIDs = inputFileIDs
	isSVG := strings.EqualFold(strings.TrimSpace(parsed.OutputFormat), "svg")
	isGIF := strings.EqualFold(strings.TrimSpace(parsed.OutputFormat), "gif")
	userMessageID := openAIImageBackendUserMessageID(payload)
	sandbox := newOpenAIWebSandboxTracker(userMessageID)
	budget := newOpenAIWebSandboxBudget(ctx)
	ctx = context.WithValue(ctx, openAIImageBackendDownloadBudgetContextKey{}, budget)
	downloader := openAIWebSandboxDownloaderFactory(client, headers, budget)
	ctx = context.WithValue(ctx, openAIImageBackendDownloaderContextKey{}, downloader)
	defer downloader.close()
	responseModel := &upstreamResponseModelObserver{}
	observeRaw := func(raw []byte) {
		e.Observe(raw)
		sandbox.Observe(raw)
		if len(sandbox.activeMessages()) > 0 {
			observeOpenAIImageBackendResponseModel(responseModel, raw)
		}
	}
	imageInputCount, fileInputCount := parsed.InputMediaCounts()
	execution := &openAIImageBackendExecutionResult{
		Model: parsed.Model, UpstreamModel: upstreamModel, TextImage: isSVG,
		ImageInputCount: imageInputCount, FileInputCount: fileInputCount,
		ImageSize: parsed.SizeTier, ImageInputSize: parsed.imageInputSize(),
		ReasoningEffort: optionalTrimmedStringPtr(parsed.Quality), Evidence: e,
	}
	if isSVG {
		execution.ReasoningEffort = optionalTrimmedStringPtr(openAIImageBackendTextReasoningEffort(parsed))
		execution.BillingModel = resolveOpenAIImagesRequestModel(parsed)
		if execution.BillingModel == "auto" || execution.BillingModel == "" {
			execution.BillingModel = upstreamModel
		}
	}
	var tracker *FirstByteTracker
	var diagnosticErr error
	ordinaryAttempts, detailReads, sandboxBatches, sandboxImages := 0, 0, 0, 0
	defer func() {
		execution.Usage = e.Usage
		execution.UpstreamResponseModel = responseModel.Model()
		execution.UpstreamResponseModelConflict = responseModel.Conflict()
		execution.ImageCount = len(execution.Items)
		for _, item := range execution.Items {
			execution.ImageOutputSizes = append(execution.ImageOutputSizes, item.Size)
		}
		if tracker != nil {
			execution.FirstByteMs = tracker.Value()
			execution.StreamFirstEventMs = tracker.StreamEventLatency()
			execution.Duration = tracker.Duration()
		}
		if err != nil {
			execution.Incomplete = true
			// A non-nil result prevents handler failover after an irreversible
			// attempt, even when the first token/image was never received.
			if e.irreversible() || len(execution.Items) > 0 || e.Usage != (OpenAIUsage{}) {
				result = execution
			}
		}
		// Only fixed local reasons and counters leave this attempt's private state.
		reason, status := "", 0
		var sandboxFailure *openAIWebSandboxError
		if errors.As(diagnosticErr, &sandboxFailure) && sandboxFailure != nil {
			reason, status = sandboxFailure.Reason, sandboxFailure.StatusCode
		} else if diagnosticErr != nil && strings.HasPrefix(diagnosticErr.Error(), "GIF validation failed:") {
			reason = diagnosticErr.Error()
		} else if diagnosticErr != nil && diagnosticErr.Error() == "WebBackend did not return a valid animated GIF" {
			reason = "invalid_animated_gif"
		}
		failureCode, evidenceCode := "", ""
		var publicFailure *OpenAIImagesUpstreamError
		if errors.As(err, &publicFailure) && publicFailure != nil {
			failureCode = publicFailure.Code
		}
		if e.FirstError != nil {
			evidenceCode = e.FirstError.Code
		}
		logger.FromContext(ctx).Info("OpenAI backend image attempt completed",
			zap.String("phase", e.Phase), zap.String("output_format", parsed.OutputFormat),
			zap.Bool("success", err == nil), zap.Int("expected_images", expectedImages), zap.Int("verified_images", len(execution.Items)),
			zap.String("error_code", failureCode), zap.String("evidence_error_code", evidenceCode), zap.Bool("stream_incomplete", e.streamIncomplete),
			zap.String("evidence_error_phase", e.firstErrorPhase), zap.String("evidence_error_source", e.firstErrorSource),
			zap.Int("ordinary_pointers_tried", ordinaryAttempts), zap.Int("fallback_detail_reads", detailReads),
			zap.Int("sandbox_batches_verified", sandboxBatches), zap.Int("sandbox_images_verified", sandboxImages),
			zap.String("candidate_error_type", fmt.Sprintf("%T", diagnosticErr)), zap.String("candidate_reason", reason), zap.Int("candidate_status", status))
	}()

	observeQuota := s.newChatGPTLimitsProgressObserver(account)
	postAndRead := func(body map[string]any, requestHeaders http.Header, continuation bool) (openAIImageBackendAssistantReply, error) {
		e.Phase = "generate_post"
		if continuation {
			e.Phase = "continuation"
		}
		turnUserID := openAIImageBackendUserMessageID(body)
		if turnUserID != userMessageID {
			userMessageID = turnUserID
			sandbox = newOpenAIWebSandboxTracker(userMessageID)
		}
		e.beginTurn(turnUserID)
		// A write/network failure cannot prove that the server did not accept it.
		e.Submission = openAIImageBackendPossiblyAccepted
		started := time.Now()
		tracker = NewFirstByteTracker(started)
		resp, postErr := client.R().SetContext(ctx).DisableAutoReadResponse().
			SetHeaders(headerToMapForOpenAIBackendTarget(requestHeaders, openAIChatGPTConversationURL)).
			SetBodyJsonMarshal(body).Post(openAIChatGPTConversationURL)
		if postErr != nil {
			return openAIImageBackendAssistantReply{}, s.wrapOpenAIImageBackendError(ctx, c, account, postErr)
		}
		if resp == nil || resp.Response == nil {
			return openAIImageBackendAssistantReply{}, openAIImageBackendTerminalError(e, io.ErrUnexpectedEOF)
		}
		if resp.Body != nil {
			defer resp.Body.Close()
			resp.Body = &firstByteReadCloser{ReadCloser: resp.Body, tracker: tracker, sse: true}
		}
		e.observeSubmission(resp.StatusCode)
		execution.RequestID = resp.Header.Get("x-request-id")
		execution.ResponseHeaders = cloneHTTPHeader(resp.Header)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return openAIImageBackendAssistantReply{}, s.wrapOpenAIImageBackendError(ctx, c, account, handleOpenAIImageBackendError(resp, errorBodyReadLimit))
		}
		e.Phase = "read_stream"
		if isSVG {
			// Bound transport buffering too; the assembled XML has its stricter
			// one-MiB budget in the tracker and final validator.
			resp.Body = &openAIImageBackendBoundedReadCloser{Reader: io.LimitReader(resp.Body, 8*openAIImageBackendSVGMaxTextBytes), Closer: resp.Body}
		}
		_, _, _, firstToken, reply, readErr := readOpenAIImageConversationStreamObserved(resp, started, observeRaw, observeQuota)
		execution.FirstTokenMs = firstToken
		if text, messageID, textErr := sandbox.AssistantText(e.ConversationID); textErr == nil {
			reply.Text, reply.MessageID = text, messageID
		} else {
			reply = openAIImageBackendAssistantReply{}
		}
		execution.AssistantText = strings.TrimSpace(reply.Text)
		execution.AssistantMessageID = strings.TrimSpace(reply.MessageID)
		if readErr != nil {
			return reply, readErr
		}
		if !e.TerminalComplete {
			return reply, io.ErrUnexpectedEOF
		}
		return reply, nil
	}

	reply, readErr := postAndRead(payload, conversationHeaders, false)
	diagnosticErr = readErr
	if !isSVG && !isGIF && len(sandbox.References(e.ConversationID)) == 0 && readErr == nil && e.canContinue(reply) {
		if progress := OpenAIResponsesImageProgressWriterFromContext(ctx); progress != nil {
			if progressErr := progress.EmitReasoning(reply.Text); progressErr != nil {
				return nil, openAIImageBackendTerminalError(e, progressErr)
			}
			if progressErr := progress.EmitReasoning(openAIImageBackendDirectGenerateReply); progressErr != nil {
				return nil, openAIImageBackendTerminalError(e, progressErr)
			}
		}
		continuation := buildOpenAIImageConversationContinuationRequest(e.ConversationID, reply.MessageID, upstreamModel)
		applyOpenAIImageBackendTimezone(continuation, openAIImageBackendTimezoneFromContext(ctx))
		continuationHeaders := cloneHTTPHeader(conversationHeaders)
		continuationHeaders.Set("X-Oai-Turn-Trace-Id", uuid.NewString())
		reply, readErr = postAndRead(continuation, continuationHeaders, true)
	}
	// HTTP rejection or a complete explicit refusal never benefits from polling.
	if readErr != nil && e.Submission == openAIImageBackendRejected {
		return nil, readErr
	}
	if isSVG {
		e.Phase = "format_validation"
		text, messageID, textErr := sandbox.AssistantText(e.ConversationID)
		var item openAIImageOutputItem
		if textErr == nil {
			item, textErr = buildOpenAIImageBackendSVGItem(text, parsed)
		}
		if textErr != nil {
			diagnosticErr = textErr
			stage, reason := "assistant_text", "unknown_svg_error"
			var trackingErr *openAIWebSandboxError
			if errors.As(textErr, &trackingErr) && trackingErr != nil {
				reason = trackingErr.Reason
			} else if strings.HasPrefix(textErr.Error(), "WebBackend SVG extract: ") {
				stage, reason = "extract", textErr.Error()
			} else if strings.HasPrefix(textErr.Error(), "WebBackend SVG validate: ") {
				stage, reason = "validate", textErr.Error()
			} else if textErr.Error() == "SVG output exceeds the text byte budget" {
				stage, reason = "extract", "text_byte_budget"
			}
			root := "other"
			trimmed := strings.TrimSpace(text)
			switch {
			case trimmed == "":
				root = "empty"
			case strings.HasPrefix(trimmed, "<escape>"):
				root = "escape"
			case strings.HasPrefix(trimmed, "<svg"):
				root = "svg"
			case strings.HasPrefix(trimmed, "<?xml"):
				root = "xml_declaration"
			case strings.HasPrefix(trimmed, "```"):
				root = "code_fence"
			}
			logger.FromContext(ctx).Warn("OpenAI SVG validation failed",
				zap.String("svg_stage", stage), zap.String("svg_reason", reason),
				zap.String("parsed_size", parsed.Size), zap.String("image_input_size", parsed.imageInputSize()),
				zap.Int("text_bytes", len(text)), zap.String("text_sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(text)))), zap.String("text_root", root),
				zap.Bool("user_binding_matches", sandbox.userID == userMessageID && userMessageID != ""),
				zap.Bool("conversation_binding_matches", sandbox.conversationID == e.ConversationID && e.ConversationID != ""),
				zap.Bool("active_branch_known", sandbox.activeMessages() != nil), zap.Bool("tracker_disabled", sandbox.disabled))
			if e.FirstError != nil {
				return nil, s.wrapOpenAIImageBackendError(ctx, c, account, e.FirstError)
			}
			if readErr != nil {
				return nil, s.wrapOpenAIImageBackendError(ctx, c, account, readErr)
			}
			return nil, openAIImageBackendFormatError("svg")
		}
		execution.Items = []openAIImageOutputItem{item}
		execution.AssistantText = ""
		execution.AssistantMessageID = messageID
		if readErr != nil {
			return execution, s.wrapOpenAIImageBackendError(ctx, c, account, readErr)
		}
		if e.FirstError != nil && e.FirstError.Code != "insufficient_quota" && e.FirstError.Code != "rate_limit_error" {
			return execution, e.FirstError
		}
		return execution, nil
	}
	if e.FirstError != nil && len(e.Assets) == 0 && len(sandbox.References(e.ConversationID)) == 0 {
		return nil, s.wrapOpenAIImageBackendError(ctx, c, account, e.FirstError)
	}

	sandboxRefs := sandbox.References(e.ConversationID)
	observeDetail := func(body []byte) {
		e.ObserveConversationDetail(body)
		sandboxRefs = append(sandboxRefs, extractOpenAIWebSandboxReferences(body, e.ConversationID, userMessageID)...)
	}
	pointers := mergeOpenAIImagePointerInfos(nil, e.ScopedAssets())
	needPoll := e.ConversationID != "" && len(pointers) < expectedImages && len(sandboxRefs) == 0 &&
		(readErr != nil || e.ToolExecuted || e.ToolCallObserved || len(pointers) > 0 || strings.TrimSpace(reply.Text) == "")
	if needPoll {
		e.Phase = "poll"
		polled, pollErr := pollOpenAIImageConversation(ctx, client, headers, e.ConversationID, inputFileIDs, timing, errorBodyReadLimit, openAIImageBackendConversationScope{UserMessageID: userMessageID}, observeDetail, func() bool { return len(sandboxRefs) > 0 })
		e.Assets = mergeOpenAIImagePointerInfos(e.Assets, polled)
		pointers = mergeOpenAIImagePointerInfos(e.ScopedAssets(), polled)
		if pollErr != nil {
			if readErr == nil {
				readErr = pollErr
			}
		} else if len(pointers) >= expectedImages && e.TerminalComplete {
			// A complete same-conversation read may recover an interrupted SSE.
			readErr = nil
		}
	}
	var items []openAIImageOutputItem
	var downloadErr, formatErr error
	downloadCurrent := 0
	ctx = context.WithValue(ctx, openAIImageBackendDownloadProgressContextKey{}, &downloadCurrent)
	attemptedPointers := make(map[string]struct{}, len(pointers))
	resolvePointers := func(candidates []openAIImagePointerInfo) {
		for _, pointer := range candidates {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if downloadErr == nil {
					downloadErr = ctxErr
				}
				return
			}
			if len(items) >= expectedImages {
				return
			}
			if _, attempted := attemptedPointers[pointer.identityKey()]; attempted {
				continue
			}
			attemptedPointers[pointer.identityKey()] = struct{}{}
			ordinaryAttempts++
			e.Phase = "download"
			resolved, resolveErr := resolveOpenAIImageBackendOutputItems(ctx, client, headers, e.ConversationID, []openAIImagePointerInfo{pointer}, parsed.ResponseFormat, errorBodyReadLimit, timing)
			if resolveErr != nil {
				diagnosticErr = resolveErr
			}
			if isGIF {
				e.Phase = "format_validation"
				if resolveErr != nil && strings.HasPrefix(resolveErr.Error(), "GIF validation failed:") {
					formatErr, resolveErr = resolveErr, nil
				}
				var validationErr error
				resolved, validationErr = validateOpenAIImageBackendGIFItems(ctx, resolved, parsed.ResponseFormat, true)
				if validationErr != nil {
					formatErr = validationErr
					diagnosticErr = validationErr
				}
			}
			// Each distinct ordinary pointer is an output; identity tracking above
			// prevents rereads while preserving independently generated equal bytes.
			items = append(items, resolved...)
			if resolveErr == nil {
				resolveErr = ctx.Err()
			}
			if resolveErr != nil {
				if downloadErr == nil {
					downloadErr = resolveErr
				}
				return
			}
		}
	}
	resolvePointers(pointers)
	// Ordinary image pointers win. Sandbox recovery only reads this generation;
	// it never submits a second generation or substitutes static data for GIF.
	if len(items) < expectedImages && e.ConversationID != "" {
		if len(sandboxRefs) == 0 && e.FirstError == nil && (readErr != nil || e.ToolExecuted || e.ToolCallObserved || len(e.Assets) > 0) {
			e.Phase = "sandbox_detail"
			detailReads++
			if detail, detailErr := downloader.ConversationDetail(e.ConversationID); detailErr == nil {
				observeDetail(detail)
				resolvePointers(e.ScopedAssets())
			} else if downloadErr == nil && readErr == nil {
				downloadErr = detailErr
			}
		}
		if len(items) < expectedImages && len(sandboxRefs) > 0 {
			e.Phase = "sandbox_download"
			downloadRefs := sandboxRefs
			if isGIF {
				downloadRefs = nil
				for _, reference := range sandboxRefs {
					name := strings.ToLower(reference.Path)
					if strings.HasSuffix(name, ".gif") || strings.HasSuffix(name, ".zip") {
						downloadRefs = append(downloadRefs, reference)
					}
				}
			}
			_, sandboxErr := downloader.downloadImagesUntil(downloadRefs, func(images []openAIWebSandboxImage) bool {
				sandboxBatches++
				sandboxImages += len(images)
				for _, image := range images {
					if isGIF && image.MIMEType != "image/gif" {
						continue
					}
					item := newOpenAIImageBackendBytesItem(image.Data, image.MIMEType, openAIImageOutputFormatFromMimeType(image.MIMEType), fmt.Sprintf("%dx%d", image.Width, image.Height), parsed.Prompt, parsed.ResponseFormat)
					item.FrameCount = image.FrameCount
					item.FrameDurationsMS = append([]int(nil), image.FrameDurationsMS...)
					items = mergeOpenAIImageBackendOutputItems(items, item)
				}
				return len(items) >= expectedImages
			})
			if sandboxErr != nil {
				diagnosticErr = sandboxErr
				if downloadErr == nil {
					downloadErr = sandboxErr
				}
			}
			if len(items) >= expectedImages && sandboxErr == nil && e.TerminalComplete {
				readErr = nil
			}
		}
	}
	execution.Items = items
	if downloadErr != nil {
		return execution, s.wrapOpenAIImageBackendError(ctx, c, account, downloadErr)
	}
	if len(items) == 0 {
		if e.FirstError != nil {
			return nil, s.wrapOpenAIImageBackendError(ctx, c, account, e.FirstError)
		}
		if readErr != nil {
			return nil, s.wrapOpenAIImageBackendError(ctx, c, account, readErr)
		}
		if isGIF && (formatErr != nil || len(sandboxRefs) > 0) {
			return nil, openAIImageBackendFormatError("gif")
		}
		return nil, openAIImageBackendPublicError("no_image_generated", "")
	}
	if readErr != nil {
		return execution, s.wrapOpenAIImageBackendError(ctx, c, account, readErr)
	}
	if e.FirstError != nil && e.FirstError.Code != "insufficient_quota" && e.FirstError.Code != "rate_limit_error" {
		return execution, e.FirstError
	}
	if len(items) < expectedImages {
		return execution, openAIImageBackendPublicError("upstream_incomplete", "")
	}
	// A later quota/tool refusal is not allowed to erase verified output.
	return execution, nil
}
