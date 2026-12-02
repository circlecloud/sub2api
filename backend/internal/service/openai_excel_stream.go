package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

type excelStreamState struct {
	mu             sync.Mutex
	terminal       string
	response       map[string]any
	usage          map[string]any
	err            error
	localUsage     bool
	finalHTTPError *excelRetryHTTPError
	quotaDetail    map[string]any // validated evidence, independent of HTTP status
	gatewayFailure bool           // locally detected protocol failure, not an accepted terminal
	diagnosticBody []byte         // private facts captured before public projection
	declared       []any          // immutable request-owned tool catalog
}

func (s *excelStreamState) snapshot() (string, map[string]any, map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminal, cloneExcelObject(s.response), cloneExcelObject(s.usage), s.err
}

type excelStreamBody struct {
	*io.PipeReader
	sourceMu               sync.Mutex
	source                 io.ReadCloser
	cancel                 context.CancelFunc
	done                   chan struct{}
	state                  *excelStreamState
	readBytes              atomic.Int64
	terminalEnd            atomic.Int64
	replayMu               sync.Mutex
	replayFinish           func(bool)
	deliveryDecided        bool
	deliveryOK             bool
	bufferedProtocolRepair bool
}

func excelBufferedProtocolRepairBody(source io.ReadCloser) bool {
	body, ok := source.(*excelStreamBody)
	return ok && body.bufferedProtocolRepair
}

// Synchronize terminal state before handing its last bytes to a compatibility
// handler. Reading is not client delivery and never commits replay.
func (b *excelStreamBody) Read(buffer []byte) (int, error) {
	n, err := b.PipeReader.Read(buffer)
	consumed := b.readBytes.Add(int64(n))
	if end := b.terminalEnd.Load(); end > 0 && consumed >= end {
		<-b.done
	}
	return n, err
}

// confirmDelivery is called by the HTTP owner after its complete successful
// write. The decision is idempotent; Close aborts an unacknowledged delivery.
func (b *excelStreamBody) confirmDelivery(ok bool) {
	b.replayMu.Lock()
	if b.deliveryDecided {
		b.replayMu.Unlock()
		return
	}
	b.deliveryDecided, b.deliveryOK = true, ok
	finish := b.replayFinish
	b.replayFinish = nil
	b.replayMu.Unlock()
	if finish != nil {
		finish(ok)
	}
}

func (b *excelStreamBody) stageReplay(finish func(bool)) {
	b.replayMu.Lock()
	decided, ok := b.deliveryDecided, b.deliveryOK
	if !decided {
		b.replayFinish = finish
	}
	b.replayMu.Unlock()
	if decided {
		finish(ok)
	}
}

func (b *excelStreamBody) closeSource() {
	b.sourceMu.Lock()
	defer b.sourceMu.Unlock()
	_ = b.source.Close()
}

func (b *excelStreamBody) Close() error {
	b.confirmDelivery(false)
	b.cancel()
	b.closeSource()
	return b.PipeReader.Close()
}

type excelSSEFrame struct {
	data     string
	event    string
	err      error
	hasData  bool
	activity bool
}

type excelStreamExtension struct {
	event     map[string]any
	eventName string
}

func excelNativeSearchEvent(name string) bool {
	switch name {
	case "response.web_search_call.in_progress", "response.web_search_call.searching", "response.web_search_call.completed":
		return true
	}
	return false
}

func excelLegalSSEEvent(name string) bool {
	return excelKnownSSEEvent(name) || excelOrdinaryExtensionEvent(name)
}

func excelKnownSSEEvent(name string) bool {
	if excelNativeSearchEvent(name) {
		return true
	}
	switch name {
	case "keepalive", "error", "response.created", "response.in_progress", "response.completed", "response.failed", "response.incomplete", "response.cancelled",
		"response.output_item.added", "response.output_item.done", "response.content_part.added", "response.content_part.done",
		"response.output_text.delta", "response.output_text.done", "response.output_text.annotation.added", "response.refusal.delta", "response.refusal.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
		"response.reasoning_text.delta", "response.reasoning_text.done", "response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		return true
	}
	return false
}

// Accept multi-line data and dispatch the last frame at EOF.
func readExcelSSEFrames(ctx context.Context, source io.Reader, frames chan<- excelSSEFrame, blockUpstreamIDE ...bool) {
	defer close(frames)
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 4096), 8*1024*1024)
	var lines []string
	var eventName string
	send := func(frame excelSSEFrame) bool {
		select {
		case frames <- frame:
			return true
		case <-ctx.Done():
			return false
		}
	}
	flush := func() bool {
		if len(lines) == 0 && eventName == "" {
			return true // SSE comments and empty records carry no application data.
		}
		frame := excelSSEFrame{data: strings.Join(lines, "\n"), event: eventName, hasData: len(lines) > 0}
		lines, eventName = nil, ""
		if len(blockUpstreamIDE) > 0 && blockUpstreamIDE[0] && isUpstreamIDEEventFrame([]byte(frame.data), frame.event) {
			return send(excelSSEFrame{activity: true})
		}
		return send(frame)
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if !flush() {
				return
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimPrefix(strings.TrimPrefix(line, "event:"), " ")
		}
		if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if !flush() {
		return
	}
	if err := scanner.Err(); err != nil {
		send(excelSSEFrame{err: err})
	}
}

type excelSSETypeError string

func (e excelSSETypeError) Error() string { return string(e) }

func excelSSEEventTypeError(message, eventName, jsonType string, redactor *excelErrorRedactor) excelSSETypeError {
	quote := func(name string) string {
		name = redactor.text(name)
		if end := 96; len(name) > end {
			for end > 0 && !utf8.RuneStart(name[end]) {
				end--
			}
			name = name[:end] + "..."
		}
		return strconv.QuoteToASCII(name)
	}
	return excelSSETypeError(fmt.Sprintf("%s (event: %s, type: %s)", message, quote(eventName), quote(jsonType)))
}

// Keep heartbeats and ignored frames out of the response assembler. Unknown
// event names are private diagnostic metadata, separate from frame contents.
func decodeExcelSSEFrame(frame excelSSEFrame, protocol ExcelToolProtocol, evidence excelDashboardEvidence, redactor *excelErrorRedactor) (map[string]any, string, error) {
	const unsupported = "unsupported Excel SSE event type"
	ordinaryHeader := !excelKnownSSEEvent(frame.event) && excelOrdinaryExtensionEvent(frame.event)
	unsupportedHeader := frame.event != "" && !excelLegalSSEEvent(frame.event)
	if !frame.hasData && frame.data == "" || frame.data == "[DONE]" || frame.event == "keepalive" && strings.TrimSpace(frame.data) == "" {
		if unsupportedHeader {
			return nil, "", excelSSEEventTypeError(unsupported, frame.event, "", redactor)
		}
		if ordinaryHeader {
			evidence.diagnostic().report("stream_event_type", "", nil, excelSSEEventTypeError(unsupported, frame.event, "", redactor))
		}
		return nil, "", nil
	}

	var event map[string]any
	var decodeErr error
	if unsupportedHeader || ordinaryHeader {
		decodeErr = decodeExcelToolJSON([]byte(frame.data), &event)
	} else {
		decodeErr = evidence.decodeTool("stream_event_json", "", []byte(frame.data), &event)
	}
	typ, _ := event["type"].(string)
	if unsupportedHeader {
		return nil, "", excelSSEEventTypeError(unsupported, frame.event, typ, redactor)
	}
	if decodeErr != nil || event == nil {
		if decodeErr == nil {
			decodeErr = errors.New("expected a JSON object")
			if !ordinaryHeader {
				evidence.report("stream_event_json", "", frame.data, decodeErr)
			}
		}
		if protocol == ExcelToolProtocolRAW && (frame.event == "" || ordinaryHeader) {
			if ordinaryHeader {
				evidence.diagnostic().report("stream_event_type", "", nil, excelSSEEventTypeError(unsupported, frame.event, "", redactor))
			}
			return nil, "", nil
		}
		if ordinaryHeader {
			return nil, "", excelSSEEventTypeError("invalid Excel SSE JSON", frame.event, "", redactor)
		}
		return nil, "", fmt.Errorf("invalid Excel SSE JSON: %w", decodeErr)
	}

	if _, exists := event["type"]; !exists && excelLegalSSEEvent(frame.event) {
		typ = frame.event
		event["type"] = typ
	}
	ordinaryType := !excelKnownSSEEvent(typ) && excelOrdinaryExtensionEvent(typ)
	if typ == "" || (frame.event != "" && frame.event != typ && !(ordinaryHeader && ordinaryType)) {
		return nil, "", excelSSEEventTypeError("Excel SSE event type mismatch", frame.event, typ, redactor)
	}
	if !excelLegalSSEEvent(typ) {
		return nil, "", excelSSEEventTypeError(unsupported, frame.event, typ, redactor)
	}
	if typ == "keepalive" {
		return nil, "", nil
	}
	return event, typ, nil
}

func excelSSETerminalEvent(typ string) bool {
	switch typ {
	case "response.completed", "response.failed", "response.incomplete", "response.cancelled":
		return true
	}
	return false
}

func excelSSEEndOfRound(event map[string]any, typ string) bool {
	if !excelSSETerminalEvent(typ) {
		return false
	}
	response, _ := event["response"].(map[string]any)
	status, _ := response["status"].(string)
	return response != nil && (status == "" || "response."+status == typ)
}

// Private classifier input; public projections are applied only at delivery.
func excelStreamFailureDetail(payload map[string]any) map[string]any {
	root := payload
	if response, ok := payload["response"].(map[string]any); ok {
		root = response
	}
	if detail, ok := root["error"].(map[string]any); ok {
		return cloneExcelObject(detail)
	}
	if detail, ok := payload["error"].(map[string]any); ok {
		return cloneExcelObject(detail)
	}
	flatError := payload["type"] == "error"
	for _, source := range []map[string]any{root, payload} {
		for _, key := range []string{"code", "message", "error_type"} {
			if _, exists := source[key]; exists {
				flatError = true
			}
		}
	}
	if !flatError {
		return map[string]any{}
	}
	detail := map[string]any{}
	for _, key := range []string{"code", "message", "param", "reason", "reason_code", "metadata", "details", "status_code", "plan_type", "resets_at", "resets_in_seconds"} {
		if value, exists := root[key]; exists {
			detail[key] = value
		} else if value, exists := payload[key]; exists {
			detail[key] = value
		}
	}
	kind, _ := root["type"].(string)
	if kind == "error" || strings.HasPrefix(kind, "response.") || kind == "" {
		kind, _ = payload["error_type"].(string)
	}
	if kind != "" {
		detail["type"] = kind
	}
	return detail
}

// Normalize a bare limit error once for the terminal-only HTTP status classifier.
// Retry permission still comes only from the original response envelope.
func excelSSEErrorFailureEvent(event, started map[string]any) map[string]any {
	normalized := cloneExcelObject(event)
	response := cloneExcelObject(started)
	if response == nil {
		response = map[string]any{}
	}
	delete(response, "usage")
	delete(response, "retryable")
	upstream, _ := event["response"].(map[string]any)
	for key, value := range cloneExcelObject(upstream) {
		response[key] = value
	}
	detail := excelStreamFailureDetail(event)
	if _, exists := detail["status_code"]; !exists {
		if status, exists := upstream["status_code"]; exists {
			detail["status_code"] = status
		} else if status, exists := event["status_code"]; exists {
			detail["status_code"] = status
		}
	}
	response["status"], response["output"], response["error"] = "failed", []any{}, detail
	if retryable, known := excelResponseRetryable(event); known {
		response["retryable"] = retryable
	} else {
		delete(response, "retryable")
	}
	normalized["type"], normalized["response"] = "response.failed", response
	delete(normalized, "retryable")
	return normalized
}

// Bare errors may finish an attempt early only when the configured SSE policy
// matches. A retryable hint alone keeps the ordinary terminal-first behavior.
func excelImmediateSSEErrorRetry(event map[string]any, settings OpenAIExcelSettings) bool {
	if event["type"] != "error" || len(settings.RetryIntervals) == 0 || excelQuotaExhausted(event) {
		return false
	}
	retryable, known := excelResponseRetryable(event)
	if known && !retryable {
		return false
	}
	if _, matched := excelRetrySSEHeaders(event, settings.RetrySSEErrorCodes); !matched {
		return false
	}
	normalized := excelSSEErrorFailureEvent(event, nil)
	_, matched := excelRetrySSEHeaders(normalized, settings.RetrySSEErrorCodes)
	payload, _ := json.Marshal(normalized)
	if status, explicit := openAIExplicitStreamFailureStatus(payload); explicit {
		matched = excelRetryHTTPStatus(status, settings.RetryStatusCodes)
	}
	if known {
		matched = retryable
	}
	return matched
}

func newExcelStreamBodyWithOptions(ctx context.Context, source io.ReadCloser, catalog excelToolCatalog, scope string, keepalive time.Duration, requireTruncationUsage bool, opts excelToolOptions) *excelStreamBody {
	if opts.redaction == nil {
		opts.redaction = excelErrorRedactorFromContext(ctx)
	}
	if opts.runtime != nil && opts.runtime.settings.ProtocolRepairEnabled {
		return newExcelBufferedRepairBody(ctx, source, catalog, scope, keepalive, requireTruncationUsage, opts)
	}
	ctx, cancel := context.WithCancel(ctx)
	opts.dashboard = excelDashboardObserve(ctx).forBody(source)
	reader, writer := io.Pipe()
	body := &excelStreamBody{PipeReader: reader, source: source, cancel: cancel, done: make(chan struct{}), state: &excelStreamState{declared: cloneExcelTools(opts.declared)}}
	// A terminal writer can be blocked in Pipe.Write rather than its select.
	// Cancellation must still release it so tentative replay is rolled back.
	go func() {
		select {
		case <-ctx.Done():
			_ = writer.CloseWithError(ctx.Err())
			body.closeSource()
		case <-body.done:
		}
	}()
	go func() {
		defer close(body.done)
		defer cancel()
		defer body.closeSource()
		state := body.state
		sequence := 0
		var emittedBytes int64
		frames := make(chan excelSSEFrame)
		go readExcelSSEFrames(ctx, source, frames, opts.blockUpstreamIDE)
		if keepalive <= 0 {
			keepalive = 15 * time.Second
		}
		ticker := time.NewTicker(keepalive)
		defer ticker.Stop()
		writeHeartbeat := func() error {
			const heartbeat = ": keepalive\n\n"
			n, err := io.WriteString(writer, heartbeat)
			emittedBytes += int64(n)
			return err
		}
		var started map[string]any
		added := map[int]bool{}
		finished := map[int]map[string]any{}
		native := map[int]map[string]any{}
		previews := newExcelToolPreviews(catalog, opts)
		var pending []map[string]any
		// Associated extensions remain private until their final native item
		// proves both permission and the original output-index correlation.
		var extensions []excelStreamExtension
		extensionBytes := 0
		observedItems := map[int]map[string]any{}
		var metadata []map[string]any
		var pendingError map[string]any
		bareErrorEOF := false
		businessSeen := false
		usageSeen := false
		replayForbidden := false
		blanks := map[string]int{}
		settings := defaultOpenAIExcelSettings()
		if opts.runtime != nil {
			settings = opts.runtime.settings
		}
		if settings.BlankDeltaThreshold < 1 || settings.BlankDeltaThreshold > 10000 {
			settings.BlankDeltaThreshold = defaultOpenAIExcelSettings().BlankDeltaThreshold
		}
		toolDone := map[int]string{}
		toolDeltas := map[int]bool{}
		unfinishedOutputIDs := map[string]bool{}
		unfinishedOutputIndexes := map[int]bool{}
		unidentifiedOutput := false
		// Messages must recover terminal-only text in output order, before a
		// later callable item. Track only text the converter actually receives.
		textParts := map[[2]int]string{}
		publishedTools := map[int]map[string]any{}
		publishedNativeCustom := map[int]map[string]any{}
		publishedToolPrefix := false
		// Text done snapshots are normalized to suffix deltas for both converters.
		outputWriteFailed := false
		var emit func(map[string]any, ...string) error
		emit = func(event map[string]any, eventNames ...string) error {
			event = opts.publicExcelEnvelope(event, publishedNativeCustom)
			part := [2]int{int(excelNumber(event["output_index"])), int(excelNumber(event["content_index"]))}
			if event["type"] == "response.output_item.done" {
				item, _ := event["item"].(map[string]any)
				if item["type"] == "message" {
					content, _ := item["content"].([]any)
					for ci, raw := range content {
						part, _ := raw.(map[string]any)
						if part["type"] == "output_text" {
							if err := emit(map[string]any{"type": "response.output_text.done", "output_index": event["output_index"], "content_index": ci, "item_id": item["id"], "text": part["text"]}); err != nil {
								return err
							}
						}
					}
				}
			}
			if event["type"] == "response.output_text.done" {
				text, _ := event["text"].(string)
				delivered := textParts[part]
				if !strings.HasPrefix(text, delivered) {
					return fmt.Errorf("Excel streamed text revised")
				}
				if len(text) > len(delivered) {
					if err := emit(map[string]any{"type": "response.output_text.delta", "output_index": event["output_index"], "content_index": event["content_index"], "item_id": event["item_id"], "delta": text[len(delivered):]}); err != nil {
						return err
					}
				}
			}
			event["sequence_number"] = sequence
			sequence++
			encoded, err := json.Marshal(event)
			if err != nil {
				return err
			}
			// Observe accepted output before pipe writes add downstream latency.
			if opts.runtime != nil && opts.runtime.observeOutput != nil {
				kind, _ := event["type"].(string)
				opts.runtime.observeOutput(encoded, kind)
			}
			wireType, _ := event["type"].(string)
			if len(eventNames) > 0 && eventNames[0] != "" {
				wireType = eventNames[0]
			}
			wire := fmt.Sprintf("event: %s\ndata: %s\n\n", wireType, encoded)
			emittedBytes += int64(len(wire))
			if event["type"] == "response.completed" {
				body.terminalEnd.Store(emittedBytes)
			}
			_, err = io.WriteString(writer, wire)
			if err != nil {
				outputWriteFailed = true
			}
			if err == nil && !opts.suppressFailedToolRetention {
				kind, _ := event["type"].(string)
				if item, ok := event["item"].(map[string]any); kind == "response.output_item.added" && ok && (item["type"] == "function_call" || item["type"] == "custom_tool_call") {
					publishedToolPrefix = true
				}
			}
			if previewState := previews.states[int(excelNumber(event["output_index"]))]; err == nil && previewState != nil && excelSelectedTransportCall(previewState.native, opts) && !opts.suppressFailedToolRetention {
				kind, _ := event["type"].(string)
				if kind == "response.function_call_arguments.delta" || kind == "response.custom_tool_call_input.delta" {
					publishedToolPrefix = true
				}
				if kind == "response.output_item.added" {
					if item, ok := event["item"].(map[string]any); ok && (item["type"] == "function_call" || item["type"] == "custom_tool_call") {
						publishedToolPrefix = true
					}
				}
			}
			if err == nil && event["type"] == "response.output_item.done" && !opts.suppressFailedToolRetention {
				if item, ok := event["item"].(map[string]any); ok && (item["type"] == "function_call" || item["type"] == "custom_tool_call") && excelToolOutputAllowed(item, catalog, opts) {
					index := int(excelNumber(event["output_index"]))
					publishedTools[index] = cloneExcelObject(item)
					if preview := previews.states[index]; preview != nil && preview.custom != nil {
						publishedNativeCustom[index] = cloneExcelObject(item)
					}
				}
			}
			if err == nil && event["type"] == "response.output_text.delta" {
				delta, _ := event["delta"].(string)
				textParts[part] += delta
			}
			return err
		}
		// After a protocol failure, consume the rest of the upstream round without
		// publishing its frames or using them to authorize replay.
		drainBeforeFailure := func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := writeHeartbeat(); err != nil {
						return
					}
				case frame, ok := <-frames:
					if !ok || frame.err != nil {
						return
					}
					if frame.activity {
						continue
					}
					event, typ, err := decodeExcelSSEFrame(frame, opts.Protocol, opts.dashboard, opts.redaction)
					if err != nil {
						opts.dashboard.diagnostic().report("stream_event_type", "", nil, err)
						continue
					}
					if excelSSEEndOfRound(event, typ) {
						return
					}
				}
			}
		}
		drainOnFailure := false
		failedOutput := false
		fail := func(err error, local ...bool) {
			if failedOutput {
				return
			}
			failedOutput = true
			evidence := opts.dashboard
			if outputWriteFailed || len(local) > 0 && local[0] ||
				ctx.Err() != nil && (err == ctx.Err() || excelDashboardOnlyCanceled(err)) {
				evidence = evidence.diagnostic()
			}
			evidence.report("stream_assembly", "", nil, err)
			state.mu.Lock()
			state.err = err
			state.gatewayFailure = excelGatewayFailure(err)
			state.diagnosticBody = nil
			var httpErr *excelRetryHTTPError
			if errors.As(err, &httpErr) {
				state.finalHTTPError = httpErr
				state.diagnosticBody = append([]byte(nil), httpErr.body...)
			}
			state.mu.Unlock()
			if drainOnFailure && !outputWriteFailed {
				drainBeforeFailure()
				if cancelErr := ctx.Err(); cancelErr != nil {
					_ = writer.CloseWithError(cancelErr)
					return
				}
			}
			if IsModelRouterBlocked(err) {
				_ = writer.CloseWithError(err)
				return
			}
			if httpErr != nil {
				var payload map[string]any
				_ = json.Unmarshal(httpErr.body, &payload)
				detail := excelPublicHTTPErrorDetail(httpErr.status, payload)
				detail["status_code"] = httpErr.status
				response := map[string]any{"status": "failed", "output": []any{}, "error": detail}
				if retryable, known := excelResponseRetryable(payload); known {
					response["retryable"] = retryable
				}
				if excelQuotaExhausted(payload) {
					excelForbidReplay(response)
				}
				if len(publishedTools) > 0 || publishedToolPrefix {
					excelMarkPartialFailure(response)
				}
				state.mu.Lock()
				public := opts.publicExcelEnvelope(map[string]any{"type": "response.failed", "response": response}, publishedNativeCustom)
				state.terminal, state.response = "response.failed", cloneExcelObject(public["response"].(map[string]any))
				state.mu.Unlock()
				_ = emit(map[string]any{"type": "response.failed", "response": response})
				_ = writer.Close()
				return
			}
			{
				detail, retryable := excelPublicFailure(err, len(publishedTools) > 0 || publishedToolPrefix)
				output := make([]any, 0, len(publishedTools))
				indexes := make([]int, 0, len(publishedTools))
				for index := range publishedTools {
					indexes = append(indexes, index)
				}
				sort.Ints(indexes)
				for _, index := range indexes {
					output = append(output, publishedTools[index])
				}
				if len(publishedTools) > 0 || publishedToolPrefix {
					retryable = false
				}
				response := cloneExcelObject(started)
				if response == nil {
					response = map[string]any{}
				}
				response["status"], response["output"], response["error"], response["retryable"] = "failed", output, detail, retryable
				if len(publishedTools) > 0 || publishedToolPrefix {
					excelMarkPartialFailure(response)
				}
				delete(response, "usage")
				state.mu.Lock()
				if state.usage != nil {
					response["usage"] = cloneExcelObject(state.usage)
				}
				public := opts.publicExcelEnvelope(map[string]any{"type": "response.failed", "response": response}, publishedNativeCustom)
				state.terminal, state.response = "response.failed", cloneExcelObject(public["response"].(map[string]any))
				state.mu.Unlock()
				_ = emit(map[string]any{"type": "response.failed", "response": response})
				_ = writer.CloseWithError(err)
				return
			}
		}

		// Native search is already executed upstream, not a client-call preview.
		isTool := func(item map[string]any) bool {
			return excelToolOutput(item) && item["type"] != "web_search_call"
		}
		deniedTools := false
		localPermissionFailure := false
		blockedIDs := map[string]bool{}
		blockedIndexes := map[int]bool{}
		blockItem := func(item map[string]any, index int) {
			businessSeen = true
			deniedTools = true
			blockedIndexes[index] = true
			if id, _ := item["id"].(string); id != "" {
				blockedIDs[id] = true
			}
		}
		emitCall := func(index int, call map[string]any) error {
			start := cloneExcelObject(call)
			start["status"] = "in_progress"
			field, eventType := "arguments", "response.function_call_arguments"
			if call["type"] == "custom_tool_call" {
				field, eventType = "input", "response.custom_tool_call_input"
			}
			start[field] = ""
			var events []map[string]any
			preview := previews.at(index)
			if preview != nil && preview.done {
				return nil
			}
			if preview == nil {
				events = append(events, map[string]any{"type": "response.output_item.added", "output_index": index, "item": start})
			}
			if preview == nil || preview.text.Len() == 0 {
				if text, _ := call[field].(string); text != "" {
					events = append(events, map[string]any{"type": eventType + ".delta", "output_index": index, "item_id": call["id"], "delta": text})
				}
			}
			events = append(events, map[string]any{"type": eventType + ".done", "output_index": index, "item_id": call["id"], field: call[field]}, map[string]any{"type": "response.output_item.done", "output_index": index, "item": call})
			for _, event := range events {
				if err := emit(event); err != nil {
					return err
				}
			}
			return nil
		}
		flushPreviews := func() error {
			// Drain in public output order. A completed message closes the shared
			// Messages converter block before a following member is opened.
			for {
				progress := false
				for _, event := range previews.events() {
					if err := emit(event); err != nil {
						return err
					}
					progress = true
				}
				remaining := pending[:0]
				for _, event := range pending {
					index := int(excelNumber(event["output_index"]))
					at, ready := previews.offset(index)
					for prior, s := range previews.states {
						if prior >= index {
							continue
						}
						for member := 0; member < s.width; member++ {
							if s.calls[member] == nil || !s.calls[member].done {
								ready = false
							}
						}
					}
					if !ready {
						remaining = append(remaining, event)
						continue
					}
					mapped := cloneExcelObject(event)
					mapped["output_index"] = at
					if err := emit(mapped); err != nil {
						return err
					}
					if event["type"] == "response.output_item.done" {
						previews.closed[index] = true
					}
					progress = true
				}
				pending = remaining
				if !progress {
					break
				}
			}
			if previews.err != nil {
				return excelToolParseError{err: previews.err}
			}
			return nil
		}
		terminal := func(event map[string]any, received bool) (terminalErr error) {
			var finishReplay func(bool)
			defer func() {
				if finishReplay != nil {
					if terminalErr != nil {
						finishReplay(false)
					} else {
						body.stageReplay(finishReplay)
					}
				}
			}()
			typ, _ := event["type"].(string)
			response, ok := event["response"].(map[string]any)
			if !ok {
				return fmt.Errorf("Excel terminal event has no response")
			}
			output, _ := response["output"].([]any)
			for i, raw := range output {
				if item, ok := raw.(map[string]any); ok && !excelToolOutputAllowed(item, catalog, opts) {
					blockItem(item, i)
				}
			}
			if deniedTools && typ == "response.completed" {
				switch response["status"] {
				case "failed", "incomplete", "cancelled":
					typ = "response." + response["status"].(string)
				default:
					typ = "response.failed"
					localPermissionFailure = true
					response["status"] = "failed"
					response["error"] = map[string]any{"code": "excel_tool_permission_denied", "message": "Excel returned an unauthorized tool output"}
				}
				event["type"] = typ
			}
			expected := strings.TrimPrefix(typ, "response.")
			if status, _ := response["status"].(string); status != "" && status != expected {
				return fmt.Errorf("Excel terminal event disagrees with response status")
			}
			response["status"] = expected
			var diagnosticBody []byte
			if typ != "response.completed" {
				diagnosticBody = excelFailureDiagnosticBody(event)
			}
			if localPermissionFailure {
				detail, _ := excelPublicFailure(excelToolError("catalog_mismatch"), len(publishedTools) > 0 || publishedToolPrefix)
				response["error"], response["retryable"] = detail, false
			}
			opts.restoreExcelEnvelope(response)
			usage, _ := response["usage"].(map[string]any)
			if excelUsagePresent(usage) {
				state.mu.Lock()
				state.usage = cloneExcelObject(usage)
				state.mu.Unlock()
			}
			if typ == "response.completed" && !excelUsagePresent(usage) {
				return fmt.Errorf("Excel completed response is missing valid usage")
			}
			if requireTruncationUsage && typ == "response.incomplete" {
				if details, ok := response["incomplete_details"].(map[string]any); ok && details["reason"] == "max_output_tokens" {
					measured, _ := response["usage"].(map[string]any)
					if !excelUsagePresent(measured) {
						return fmt.Errorf("Excel truncated response is missing valid usage")
					}
				}
			}
			var mapped []any
			var offsets []int
			if typ == "response.completed" {
				if err := previews.validateNativeCustomTerminal(output); err != nil {
					return err
				}
				for index, item := range finished {
					if item["type"] != "message" {
						continue
					}
					if index >= len(output) {
						return fmt.Errorf("Excel terminal is missing completed text")
					}
					final, ok := output[index].(map[string]any)
					if !ok || !reflect.DeepEqual(item["content"], final["content"]) {
						return fmt.Errorf("Excel completed text revised")
					}
				}
				for index, item := range native {
					if _, done := toolDone[index]; excelSelectedTransportCall(item, opts) && !previews.states[index].localJSON && (finished[index] == nil || !done || !toolDeltas[index]) {
						return excelToolError("incomplete_tool_call")
					}
					if index < 0 || index >= len(output) {
						return fmt.Errorf("Excel terminal is missing a native tool item")
					}
					final, ok := output[index].(map[string]any)
					if !ok || !excelNativeIdentityEqual(final["id"], item["id"]) || !excelNativeIdentityEqual(final["call_id"], item["call_id"]) {
						return excelToolError("streamed_identity_mismatch")
					}
					if done := finished[index]; done != nil && !reflect.DeepEqual(done, final) {
						return excelToolError("streamed_arguments_mismatch")
					}
				}
				// Terminal-only suffixes are observed before validation but withheld
				// from the wire until every sibling call and replay record is valid.
				for index, raw := range output {
					previews.seen[index] = true
					item, ok := raw.(map[string]any)
					if !ok || !isTool(item) || item["type"] == "custom_tool_call" {
						continue
					}
					if state := previews.states[index]; state != nil && state.localJSON {
						continue
					}
					field, _ := excelCallField(item)
					snapshot, _ := item[field].(string)
					if err := previews.observe(index, item, "", &snapshot, true); err != nil {
						return err
					}
				}
				previewEvents := previews.events()
				if previews.err != nil {
					return excelToolParseError{err: previews.err}
				}
				var records map[string]map[string]any
				var err error
				mapped, records, offsets, err = prepareExcelOutput(output, catalog, opts)
				if err != nil {
					for _, value := range output {
						if item, ok := value.(map[string]any); ok && isTool(item) {
							return excelToolParseError{err: err}
						}
					}
					return err
				}
				for _, p := range pending {
					index := int(excelNumber(p["output_index"]))
					if index < 0 || index >= len(output) {
						return fmt.Errorf("Excel output event index out of bounds")
					}
				}
				if err = previews.reconcile(output, mapped, offsets, records); err != nil {
					return excelToolParseError{err: err}
				}
				for _, saved := range extensions {
					extension := saved.event
					index, err := excelStreamExtensionIndex(extension, output)
					if err != nil {
						return err
					}
					extension["output_index"] = offsets[index]
					final := output[index].(map[string]any)
					if isTool(final) {
						end := len(mapped)
						if index+1 < len(offsets) {
							end = offsets[index+1]
						}
						if end-offsets[index] != 1 {
							return excelToolError("streamed_identity_mismatch")
						}
						call := mapped[offsets[index]].(map[string]any)
						extension["item_id"] = call["id"]
						if _, exists := extension["item"]; exists {
							extension["item"] = cloneExcelObject(call)
						}
					}
				}
				for index, state := range previews.states {
					if state.localJSON {
						state.validated[0] = mapped[offsets[index]].(map[string]any)
					}
				}
				previews.terminalValidated = true
				previewEvents = append(previewEvents, previews.events()...)
				if previews.err != nil {
					return excelToolParseError{err: previews.err}
				}
				if err = ctx.Err(); err != nil {
					return err
				}
				if finishReplay, err = excelToolReplay.beginBatch(scope, records); err != nil {
					return err
				}
				for _, preview := range previewEvents {
					if err := emit(preview); err != nil {
						return err
					}
				}
			} else {
				// Failure cannot authorize new tools or commit replay. Keep only
				// validated calls whose done event was already delivered successfully.
				retained := map[int]map[string]any{}
				if !opts.suppressFailedToolRetention {
					for index, item := range publishedTools {
						retained[index] = item
					}
				}
				offsets = make([]int, len(output))
				for i, raw := range output {
					item, ok := raw.(map[string]any)
					if !ok {
						return fmt.Errorf("invalid Excel output item")
					}
					if isTool(item) || !excelToolOutputAllowed(item, catalog, opts) {
						continue
					}
					// Failed terminal snapshots are not trusted output declarations.
					// Preserve ordinary text structurally, never arbitrary diagnostic fields.
					projected := excelPublicOutputProjection([]any{item}, true)
					if len(projected) != 1 {
						continue
					}
					item = projected[0].(map[string]any)
					index := i
					for prior, done := range finished {
						if id, _ := item["id"].(string); id != "" && done["id"] == id {
							index = prior
							break
						}
					}
					index = previews.failureIndex(index)
					for retained[index] != nil {
						index++
					}
					retained[index] = item
				}
				indexes := make([]int, 0, len(retained))
				for index := range retained {
					indexes = append(indexes, index)
				}
				sort.Ints(indexes)
				mapped = make([]any, 0, len(indexes))
				for _, index := range indexes {
					mapped = append(mapped, retained[index])
				}
			}
			if typ != "response.completed" {
				for _, p := range pending {
					index := int(excelNumber(p["output_index"]))
					id, _ := p["item_id"].(string)
					if blockedIndexes[index] || blockedIDs[id] {
						continue
					}
					mappedEvent := cloneExcelObject(p)
					mappedEvent["output_index"] = previews.failureIndex(index)
					if err := emit(mappedEvent); err != nil {
						return err
					}
				}
				pending = nil
			}
			for i, raw := range output {
				item := raw.(map[string]any)
				if isTool(item) {
					if typ == "response.completed" {
						end := len(mapped)
						if i+1 < len(offsets) {
							end = offsets[i+1]
						}
						for j := offsets[i]; j < end; j++ {
							if err := emitCall(j, mapped[j].(map[string]any)); err != nil {
								return err
							}
						}
					}
					continue
				}
				for _, p := range pending {
					if int(excelNumber(p["output_index"])) == i {
						mappedEvent := cloneExcelObject(p)
						mappedEvent["output_index"] = offsets[i]
						if typ != "response.completed" {
							mappedEvent["output_index"] = previews.failureIndex(i)
						}
						if err := emit(mappedEvent); err != nil {
							return err
						}
					}
				}
				if typ == "response.completed" && item["type"] == "message" {
					content, _ := item["content"].([]any)
					for contentIndex, rawPart := range content {
						part, ok := rawPart.(map[string]any)
						if !ok || part["type"] != "output_text" {
							continue
						}
						text, _ := part["text"].(string)
						delivered := textParts[[2]int{offsets[i], contentIndex}]
						if !strings.HasPrefix(text, delivered) {
							return fmt.Errorf("Excel streamed text revised")
						}
						if text == delivered {
							continue
						}
						if err := emit(map[string]any{"type": "response.output_text.delta", "output_index": offsets[i], "content_index": contentIndex, "item_id": item["id"], "delta": text[len(delivered):]}); err != nil {
							return err
						}
						if err := emit(map[string]any{"type": "response.output_text.done", "output_index": offsets[i], "content_index": contentIndex, "item_id": item["id"], "text": text}); err != nil {
							return err
						}
					}
				}
			}
			if typ == "response.completed" {
				for _, extension := range extensions {
					if err := emit(extension.event, extension.eventName); err != nil {
						return err
					}
				}
			}
			response["output"] = mapped
			if typ != "response.completed" && (len(publishedTools) > 0 || publishedToolPrefix) {
				excelMarkPartialFailure(response)
			}
			publicEvent := opts.publicExcelEnvelope(event, publishedNativeCustom)
			publicResponse, _ := publicEvent["response"].(map[string]any)
			state.mu.Lock()
			state.terminal = typ
			state.response = cloneExcelObject(publicResponse)
			state.gatewayFailure = false
			state.diagnosticBody = diagnosticBody
			if typ != "response.completed" {
				state.err = fmt.Errorf("Excel upstream ended with %s", typ)
				if bareErrorEOF {
					state.err = errors.New("Excel upstream emitted an error event")
				}
			}
			state.mu.Unlock()
			if received && typ == "response.completed" {
				opts.dashboard.completed()
			}
			if err := emit(event); err != nil {
				return err
			}
			return nil
		}
		retrySource := func(headers http.Header) (io.ReadCloser, error) {
			type result struct {
				source io.ReadCloser
				err    error
			}
			ready := make(chan result)
			go func() {
				next, err := opts.runtime.retry(ctx, headers)
				select {
				case ready <- result{next, err}:
				case <-ctx.Done():
					if next != nil {
						_ = next.Close()
					}
				}
			}()
			for {
				select {
				case r := <-ready:
					return r.source, r.err
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-ticker.C:
					if err := writeHeartbeat(); err != nil {
						return nil, err
					}
				}
			}
		}
		for {
			select {
			case <-ctx.Done():
				state.mu.Lock()
				state.err = ctx.Err()
				state.mu.Unlock()
				_ = writer.CloseWithError(ctx.Err())
				return
			case <-ticker.C:
				if err := writeHeartbeat(); err != nil {
					_ = writer.CloseWithError(err)
					return
				}
			case frame, ok := <-frames:
				drainOnFailure = false
				if err := ctx.Err(); err != nil {
					state.mu.Lock()
					state.err = err
					state.mu.Unlock()
					_ = writer.CloseWithError(err)
					return
				}
				if (!ok || frame.err != nil) && pendingError != nil {
					bareErrorEOF = true
					response := cloneExcelObject(started)
					if response == nil {
						response = map[string]any{}
					}
					response["status"], response["output"], response["error"] = "failed", []any{}, excelStreamFailureDetail(pendingError)
					delete(response, "usage")
					delete(response, "retryable")
					if pendingResponse, ok := pendingError["response"].(map[string]any); ok {
						if usage, ok := pendingResponse["usage"].(map[string]any); ok && excelUsagePresent(usage) {
							response["usage"] = cloneExcelObject(usage)
						}
					}
					if retryable, valid := excelResponseRetryable(pendingError); valid {
						response["retryable"] = retryable
					}
					failure := map[string]any{"type": "response.failed", "response": response}
					if _, matched := excelRetrySSEHeaders(pendingError, settings.RetrySSEErrorCodes); matched {
						failure = excelSSEErrorFailureEvent(pendingError, started)
					}
					data, _ := json.Marshal(failure)
					frame, ok = excelSSEFrame{data: string(data)}, true
				}
				if !ok || frame.err != nil {
					if deniedTools {
						response := cloneExcelObject(started)
						if response == nil {
							response = map[string]any{}
						}
						if len(finished) > 0 {
							indexes := make([]int, 0, len(finished))
							for index := range finished {
								indexes = append(indexes, index)
							}
							sort.Ints(indexes)
							output := make([]any, 0, len(indexes))
							for _, index := range indexes {
								if !isTool(finished[index]) {
									output = append(output, finished[index])
								}
							}
							response["output"] = output
						}
						localPermissionFailure = true
						response["status"] = "failed"
						response["error"] = map[string]any{"code": "excel_tool_permission_denied", "message": "Excel returned an unauthorized tool output"}
						if err := terminal(map[string]any{"type": "response.failed", "response": response}, false); err != nil {
							fail(err)
						} else {
							_ = writer.Close()
						}
						return
					}
					err := frame.err
					if err == nil {
						err = errors.New("Excel stream ended without a terminal response")
						for _, s := range previews.states {
							if s.parser == nil {
								continue
							}
							s.parser.finish()
							for _, event := range s.parser.drainEvents() {
								if event.kind == "error" {
									err = event.err
								}
							}
						}
					}
					fail(err, frame.err == http.ErrBodyReadAfterClose || frame.err == nil && ctx.Err() != nil)
					return
				}
				if frame.activity {
					continue
				}
				event, typ, decodeErr := decodeExcelSSEFrame(frame, opts.Protocol, opts.dashboard, opts.redaction)
				drainOnFailure = !excelSSEEndOfRound(event, typ)
				if decodeErr != nil {
					fail(decodeErr)
					return
				}
				if event == nil {
					continue
				}
				if (typ == "error" || typ == "response.failed" || typ == "response.incomplete" || typ == "response.cancelled") && excelQuotaExhausted(event) {
					state.mu.Lock()
					state.quotaDetail = excelSafeErrorDetail(event)
					state.mu.Unlock()
				}
				if retryable, known := excelResponseRetryable(event); known && !retryable {
					replayForbidden = true
				}
				if excelQuotaExhausted(event) {
					replayForbidden = true
				}
				if usage, _ := event["usage"].(map[string]any); len(usage) > 0 {
					usageSeen = true
				}
				if response, _ := event["response"].(map[string]any); response != nil {
					if usage, _ := response["usage"].(map[string]any); len(usage) > 0 {
						usageSeen = true
					}
					if typ == "error" || typ == "response.created" || typ == "response.in_progress" {
						if output, _ := response["output"].([]any); len(output) > 0 {
							replayForbidden = true
						}
					}
				}
				if typ == "error" {
					opts.dashboard.upstream().report("stream_upstream_error", "", frame.data, fmt.Errorf("Excel upstream returned an error event"))
					pendingError = event
					if replayForbidden || usageSeen || businessSeen || len(publishedTools) > 0 || publishedToolPrefix || state.quotaDetail != nil || opts.runtime == nil || opts.runtime.retry == nil || !excelImmediateSSEErrorRetry(event, settings) {
						continue // Other errors still let a following terminal own settlement.
					}
					// Feed the existing retry/terminal path without waiting for another frame.
					bareErrorEOF = true
					event = excelSSEErrorFailureEvent(event, started)
					typ = "response.failed"
				}
				if typ == "response.failed" || typ == "response.incomplete" || typ == "response.cancelled" {
					opts.dashboard.upstream().report("stream_upstream_terminal", "", frame.data, fmt.Errorf("Excel upstream returned %s", typ))
					if response, ok := event["response"].(map[string]any); ok {
						detail := excelStreamFailureDetail(event)
						if pendingError != nil {
							for key, value := range excelStreamFailureDetail(pendingError) {
								if _, exists := detail[key]; !exists {
									detail[key] = value
								}
							}
						}
						originalDetail, _ := response["error"].(map[string]any)
						pendingDetail, _ := pendingError["error"].(map[string]any)
						headers := excelSafeRetryHeaders(event, response, originalDetail, pendingError, pendingDetail)
						delete(event, "headers")
						delete(response, "headers")
						if len(headers) > 0 {
							safe := map[string]any{}
							for key := range headers {
								safe[key] = headers.Get(key)
							}
							response["headers"] = safe
						}
						if len(detail) > 0 {
							response["error"] = detail
						}
						if _, valid := response["retryable"].(bool); !valid {
							delete(response, "retryable")
						}
						if len(publishedTools) > 0 || publishedToolPrefix || state.quotaDetail != nil {
							excelForbidReplay(response)
						}
					}
					delete(event, "retryable")
					// Status and retry classifiers must inspect the integrated envelope.
					data, _ := json.Marshal(event)
					frame.data = string(data)
				}
				// Count all deltas before filtering: a blocked tool cannot keep the
				// stream alive indefinitely by sending otherwise invisible blanks.
				blankLimit := false
				id, _ := event["item_id"].(string)
				if strings.HasSuffix(typ, ".delta") && strings.TrimSpace(id) != "" {
					key := id
					if delta, ok := event["delta"].(string); ok {
						if strings.TrimSpace(delta) == "" {
							blanks[key]++
						} else {
							blanks[key] = 0
						}
						blankLimit = blanks[key] >= settings.BlankDeltaThreshold
					}
				}
				if blankLimit {
					drainOnFailure = false
				}
				// Authorize before retry, blank completion, or any direct event output.
				item, hasItem := event["item"].(map[string]any)
				guardIndex := int(excelNumber(event["output_index"]))
				_, indexed := event["output_index"]
				rejected := false
				if hasItem && !excelToolOutputAllowed(item, catalog, opts) {
					blockItem(item, guardIndex)
					rejected = true
				}
				if (id != "" && blockedIDs[id]) || (indexed && blockedIndexes[guardIndex]) {
					if typ != "response.completed" && typ != "response.failed" && typ != "response.incomplete" && typ != "response.cancelled" {
						rejected = true
					}
				}
				if excelToolEvent(typ) {
					supported := typ == "response.function_call_arguments.delta" || typ == "response.function_call_arguments.done" || typ == "response.custom_tool_call_input.delta" || typ == "response.custom_tool_call_input.done"
					search := excelNativeSearchEvent(typ)
					if (!supported && !search) || opts.toolsDisabled || search && opts.validateChoice("", "web_search_call") != nil {
						deniedTools, rejected = true, true
						if id != "" {
							blockedIDs[id] = true
						}
						if indexed {
							blockedIndexes[guardIndex] = true
						}
					}
				}
				if rejected {
					businessSeen = true
					if blankLimit {
						fail(errors.New("upstream_blank_delta_limit: unauthorized tool output"))
						return
					}
					continue
				}
				if typ == "response.created" || typ == "response.in_progress" {
					if response, ok := event["response"].(map[string]any); ok {
						output, _ := response["output"].([]any)
						safe := make([]any, 0, len(output))
						for i, raw := range output {
							item, ok := raw.(map[string]any)
							if !ok {
								continue
							}
							if !excelToolOutputAllowed(item, catalog, opts) {
								blockItem(item, i)
							}
							if !excelToolOutput(item) {
								safe = append(safe, item)
							}
						}
						response["output"] = safe
					}
				}
				usageSeen = usageSeen || excelEventHasMeasuredUsage(event)
				headers, matched := excelRetrySSEHeaders(event, settings.RetrySSEErrorCodes)
				var explicitFailure *excelRetryHTTPError
				if status, explicit := openAIExplicitStreamFailureStatus([]byte(frame.data)); explicit {
					// Preserve the raw envelope for HTTP policy diagnostics. Status takes
					// precedence over legacy SSE error-code retry and 429 attribution.
					headers = make(http.Header)
					if opts.runtime != nil && opts.runtime.headers != nil {
						for key, values := range opts.runtime.headers() {
							headers[key] = append([]string(nil), values...)
						}
					}
					response, _ := event["response"].(map[string]any)
					detail, _ := response["error"].(map[string]any)
					for key, values := range excelSafeRetryHeaders(event, response, detail) {
						headers[key] = values
					}
					explicitFailure = &excelRetryHTTPError{status: status, headers: headers, body: openAIStreamFailedEventPassthroughBody([]byte(frame.data), "")}
					matched = excelRetryHTTPStatus(status, settings.RetryStatusCodes)
				}
				retryable, retryableKnown := excelResponseRetryable(event)
				if retryableKnown {
					matched = retryable
				}
				if state.quotaDetail != nil || replayForbidden {
					matched = false
				}
				if matched && excelSSETerminalEvent(typ) && typ != "response.completed" && (bareErrorEOF || !drainOnFailure) &&
					len(settings.RetryIntervals) > 0 && !usageSeen && !businessSeen && len(publishedTools) == 0 && opts.runtime != nil && opts.runtime.retry != nil {
					opts.dashboard.diagnostic().report("stream_retry", "", frame.data, fmt.Errorf("Excel upstream returned %s", typ))
					body.closeSource()
					// Drain the old reader before replacing its source and metadata.
					for range frames {
					}
					var diagnosticHeaders http.Header
					if opts.runtime.headers != nil {
						diagnosticHeaders = opts.runtime.headers()
					}
					var finishDiagnostic func(bool)
					if opts.runtime.diagnose != nil {
						finishDiagnostic = opts.runtime.diagnose(http.StatusOK, diagnosticHeaders, excelFailureDiagnosticBody(event), nil)
					}
					next, retryErr := retrySource(headers)
					if finishDiagnostic != nil {
						finishDiagnostic(next != nil || retryErr != nil)
					}
					var retryHTTPErr *excelRetryHTTPError
					if retryErr != nil && (explicitFailure == nil || errors.As(retryErr, &retryHTTPErr)) {
						fail(retryErr, true)
						return
					}
					// A reconnect transport failure retains the original explicit SSE
					// terminal and its HTTP status ownership.
					if next != nil {
						body.sourceMu.Lock()
						body.source = next
						body.sourceMu.Unlock()
						if ctx.Err() != nil {
							body.closeSource()
							fail(ctx.Err(), true)
							return
						}
						opts.dashboard = opts.dashboard.forBody(next)
						previews.opts.dashboard = opts.dashboard
						frames = make(chan excelSSEFrame)
						go readExcelSSEFrames(ctx, next, frames, opts.blockUpstreamIDE)
						metadata = nil
						pendingError = nil
						bareErrorEOF = false
						started = nil
						continue
					}
				}
				if explicitFailure != nil {
					state.mu.Lock()
					state.finalHTTPError = explicitFailure
					state.mu.Unlock()
				}
				if typ != "response.created" && typ != "response.in_progress" {
					businessSeen = true
					for _, saved := range metadata {
						if err := emit(saved); err != nil {
							_ = writer.CloseWithError(err)
							return
						}
					}
					metadata = nil
				}
				if (typ == "response.output_item.added" || typ == "response.output_item.done") && isTool(item) {
					id, _ := item["id"].(string)
					if _, indexed := event["output_index"]; !indexed && id == "" {
						fail(excelToolError("invalid_native_identity"))
						return
					}
				}
				index := 0
				if strings.HasPrefix(typ, "response.custom_tool_call_input.") {
					if _, indexed := event["output_index"]; !indexed {
						fail(excelToolError("invalid_native_identity"))
						return
					}
				}
				if value, exists := event["output_index"]; exists {
					n, ok := excelNumericValue(value)
					if !ok || n < 0 || n > math.MaxInt32 || math.Trunc(n) != n {
						fail(fmt.Errorf("invalid Excel output index"))
						return
					}
					index = int(n)
				} else if strings.HasPrefix(typ, "response.function_call_arguments.") || strings.HasPrefix(typ, "response.custom_tool_call_input.") {
					id, _ := event["item_id"].(string)
					found := false
					for i, item := range native {
						if id != "" && item["id"] == id {
							if found {
								fail(fmt.Errorf("ambiguous Excel tool identity"))
								return
							}
							index = i
							found = true
						}
					}
					if !found {
						fail(excelToolError("invalid_native_identity"))
						return
					}
					event["output_index"] = index
				}
				outputEvent := strings.HasPrefix(typ, "response.output_") || strings.HasPrefix(typ, "response.content_") || strings.HasPrefix(typ, "response.reasoning_") || strings.HasPrefix(typ, "response.refusal")
				if excelKnownSSEEvent(typ) && outputEvent && typ != "response.output_item.added" && typ != "response.output_item.done" {
					_, indexed := event["output_index"]
					toolOwner := excelToolOutput(item)
					for ownerIndex, owner := range observedItems {
						if excelToolOutput(owner) && (indexed && ownerIndex == index || !indexed && id != "" && owner["id"] == id) {
							toolOwner = true
						}
					}
					if toolOwner {
						fail(excelToolError("call_type_mismatch"))
						return
					}
				}
				extension := !excelKnownSSEEvent(typ)
				if extension {
					if excelExtensionHasToolData(event) {
						fail(excelToolError("catalog_mismatch"))
						return
					}
					if _, exists := event["delta"]; exists {
						if _, ok := event["delta"].(string); !ok {
							fail(fmt.Errorf("invalid Excel extension delta"))
							return
						}
					}
					if value, exists := event["item_id"]; exists {
						if id, ok := value.(string); !ok || strings.TrimSpace(id) == "" {
							fail(excelToolError("invalid_native_identity"))
							return
						}
					}
					_, indexed := event["output_index"]
					if indexed && observedItems[index] != nil && id != "" && observedItems[index]["id"] != id {
						fail(excelToolError("streamed_identity_mismatch"))
						return
					}
					if indexed || id != "" || hasItem {
						if blankLimit {
							fail(errors.New("upstream_blank_delta_limit: consecutive blank deltas"))
							return
						}
						if _, delta := event["delta"]; delta {
							if id != "" {
								unfinishedOutputIDs[id] = true
							}
							if indexed {
								unfinishedOutputIndexes[index] = true
							}
						}
						if len(frame.data)+len(frame.event) > excelToolOuterMaxBytes-extensionBytes {
							fail(fmt.Errorf("Excel extension byte limit exceeded"))
							return
						}
						extensionBytes += len(frame.data) + len(frame.event)
						extensions = append(extensions, excelStreamExtension{event: cloneExcelObject(event), eventName: frame.event})
						continue
					}
				}
				if hasItem && (typ == "response.output_item.added" || typ == "response.output_item.done") {
					if prior := observedItems[index]; prior != nil && (!excelNativeIdentityEqual(prior["id"], item["id"]) || !excelNativeIdentityEqual(prior["type"], item["type"])) {
						fail(excelToolError("streamed_identity_mismatch"))
						return
					}
					observedItems[index] = cloneExcelObject(item)
				}
				if _, indexed := event["output_index"]; indexed {
					previews.seen[index] = true
				}
				toolEvent := isTool(item) || strings.HasPrefix(typ, "response.function_call_arguments.") || strings.HasPrefix(typ, "response.custom_tool_call_input.")
				if outputEvent && !toolEvent {
					id, _ := event["item_id"].(string)
					if item != nil {
						id, _ = item["id"].(string)
					}
					_, indexed := event["output_index"]
					if typ == "response.output_item.done" {
						delete(unfinishedOutputIDs, id)
						delete(unfinishedOutputIndexes, index)
					} else {
						unchanged := false
						if delta, ok := event["delta"].(string); ok && delta == "" && strings.HasSuffix(typ, ".delta") {
							for _, done := range finished {
								if id != "" && done["id"] == id {
									unchanged = true
									break
								}
							}
						}
						if !unchanged {
							if id != "" {
								unfinishedOutputIDs[id] = true
							}
							if indexed {
								unfinishedOutputIndexes[index] = true
							}
							if id == "" && !indexed {
								unidentifiedOutput = true
							}
						}
					}
				}
				if blankLimit {
					blankErr := errors.New("upstream_blank_delta_limit: consecutive blank deltas")
					selectedWire := false
					for _, call := range native {
						selectedWire = selectedWire || excelSelectedTransportCall(call, opts) && opts.Protocol != ExcelToolProtocolJSON || call["type"] == "custom_tool_call"
					}
					if selectedWire || settings.BlankDeltaAction != "complete_tools" || opts.runtime == nil || opts.runtime.count == nil {
						fail(blankErr)
						return
					}
					output := make([]any, len(previews.seen))
					localJSON := map[int]bool{}
					valid := !deniedTools && len(native) > 0 && len(unfinishedOutputIDs) == 0 && len(unfinishedOutputIndexes) == 0 && !unidentifiedOutput
					currentID, _ := event["item_id"].(string)
					if item := native[index]; item != nil {
						_, prefix := excelCallField(item)
						if item["id"] != currentID || typ != prefix+".delta" {
							valid = false
						}
					} else {
						// A text/reasoning delta without its complete item snapshot cannot
						// authorize completion of an otherwise finished tool batch.
						item := finished[index]
						delta, _ := event["delta"].(string)
						if item == nil || item["id"] != currentID || delta != "" {
							valid = false
						}
					}
					for i := range previews.seen {
						if i < 0 || i >= len(output) {
							valid = false
							break
						}
						item := cloneExcelObject(finished[i])
						if native[i] != nil {
							state := previews.states[i]
							if state == nil || !excelToolDeclared(state.names[0], catalog) {
								valid = false
								break
							}
							if excelSelectedTransportCall(native[i], opts) {
								candidate, err := previews.jsonBlankCompletion(i)
								if err != nil {
									valid = false
									break
								}
								output[i], localJSON[i] = candidate, true
								continue
							}
							item = cloneExcelObject(native[i])
							field, _ := excelCallField(item)
							text := previews.states[i].raw.String()
							if i == index && strings.HasSuffix(typ, ".delta") {
								if delta, ok := event["delta"].(string); ok {
									text += delta
								}
							}
							item[field] = text
							item["status"] = "completed"
							if item["type"] == "custom_tool_call" {
								if snapshot, done := toolDone[i]; done {
									if text != snapshot {
										valid = false
									}
								} else if finished[i] == nil {
									valid = false
								}
							}
							if done := finished[i]; done != nil {
								if field == "arguments" {
									var before, after any
									prior, _ := done[field].(string)
									if decodeExcelToolJSON([]byte(prior), &before) != nil || decodeExcelToolJSON([]byte(text), &after) != nil || !excelJSONEqual(before, after) {
										valid = false
									}
								} else if done[field] != text {
									valid = false
								}
							}
						}
						if item == nil {
							valid = false
							break
						}
						if status, _ := item["status"].(string); status != "" && status != "completed" {
							valid = false
						}
						output[i] = item
					}
					if !valid {
						fail(blankErr)
						return
					}
					if _, _, _, err := prepareExcelOutput(output, catalog, opts); err != nil {
						fail(blankErr)
						return
					}
					usage, err := opts.runtime.count(output)
					if err != nil || !excelUsagePresent(usage) {
						logger.L().Warn("Excel blank completion token count failed", zap.Error(err))
						fail(blankErr)
						return
					}
					response := cloneExcelObject(started)
					if response == nil {
						response = map[string]any{}
					}
					// Equivalent native JSON may acquire trailing whitespace after done.
					// Keep that spelling for local counting without revising client tools.
					for i, item := range output {
						if native[i] != nil && finished[i] != nil {
							finished[i] = item.(map[string]any)
						}
					}
					for index := range localJSON {
						previews.states[index].localJSON = true
					}
					response["status"] = "completed"
					response["output"] = output
					response["usage"] = usage
					state.mu.Lock()
					state.localUsage = true
					state.mu.Unlock()
					if err = terminal(map[string]any{"type": "response.completed", "response": response}, false); err != nil {
						state.mu.Lock()
						state.usage = nil
						state.localUsage = false
						state.mu.Unlock()
						fail(blankErr)
					} else {
						_ = writer.Close()
					}
					return
				}
				customState := previews.states[index]
				if item["type"] == "custom_tool_call" || customState != nil && customState.custom != nil && (typ == "response.output_item.added" || typ == "response.output_item.done" || strings.HasPrefix(typ, "response.function_call_arguments.") || strings.HasPrefix(typ, "response.custom_tool_call_input.")) {
					if _, indexed := event["output_index"]; !indexed {
						fail(excelToolError("invalid_native_identity"))
						return
					}
					if err := previews.observeNativeCustom(index, event); err != nil {
						fail(err)
						return
					}
					if typ == "response.output_item.added" {
						added[index], native[index] = true, cloneExcelObject(item)
					}
					if typ == "response.output_item.done" {
						finished[index] = cloneExcelObject(item)
					}
					if err := flushPreviews(); err != nil {
						fail(err)
						return
					}
					continue
				}
				switch typ {
				case "response.created", "response.in_progress":
					if r, ok := event["response"].(map[string]any); ok {
						opts.restoreExcelEnvelope(r)
						if started == nil {
							started = cloneExcelObject(r)
						} else {
							for key, value := range r {
								started[key] = value
							}
						}
					}
					if !businessSeen && len(settings.RetryIntervals) > 0 {
						metadata = append(metadata, event)
						continue
					}
				case "response.output_item.added":
					if candidate, _ := event["item"].(map[string]any); excelSelectedTransportCall(candidate, opts) && added[index] {
						fail(excelToolError("duplicate_tool_stage"))
						return
					}
					previews.seen[index] = true
					added[index] = true
					item, _ := event["item"].(map[string]any)
					if isTool(item) {
						native[index] = cloneExcelObject(item)
						field, _ := excelCallField(item)
						snapshot, _ := item[field].(string)
						if excelSelectedTransportCall(item, opts) {
							if value, exists := item[field]; exists {
								if text, ok := value.(string); !ok || text != "" {
									fail(excelToolError("streamed_arguments_mismatch"))
									return
								}
							}
						}
						if err := previews.observe(index, item, "", &snapshot, false); err != nil {
							fail(err)
							return
						}
						if err := flushPreviews(); err != nil {
							fail(err)
							return
						}
						continue
					}
				case "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
					if native[index] == nil {
						fail(excelToolError("invalid_native_identity"))
						return
					}
					if id, _ := event["item_id"].(string); id != "" && !excelNativeIdentityEqual(id, native[index]["id"]) {
						fail(excelToolError("streamed_identity_mismatch"))
						return
					}
					field, prefix := excelCallField(native[index])
					if !strings.HasPrefix(typ, prefix+".") {
						fail(excelToolError("call_type_mismatch"))
						return
					}
					delta, deltaOK := event["delta"].(string)
					if strings.HasSuffix(typ, ".delta") && !deltaOK {
						fail(excelToolError("arguments_type"))
						return
					}
					var snapshot *string
					if strings.HasSuffix(typ, ".done") {
						text, ok := event[field].(string)
						if !ok {
							fail(excelToolError("arguments_type"))
							return
						}
						snapshot = &text
					}
					if excelSelectedTransportCall(native[index], opts) {
						if _, exists := toolDone[index]; exists {
							fail(excelToolError("duplicate_tool_stage"))
							return
						}
						if snapshot != nil && !toolDeltas[index] {
							fail(excelToolError("incomplete_tool_call"))
							return
						}
						if snapshot != nil && toolDeltas[index] && (previews.states[index] == nil || previews.states[index].raw.String() != *snapshot) {
							fail(excelToolError("streamed_arguments_mismatch"))
							return
						}
					}
					if strings.HasSuffix(typ, ".delta") {
						toolDeltas[index] = true
					}
					if snapshot != nil {
						toolDone[index] = *snapshot
					}
					if err := previews.observe(index, nil, delta, snapshot, false); err != nil {
						fail(err)
						return
					}
					if err := flushPreviews(); err != nil {
						fail(err)
						return
					}
					continue
				case "response.output_item.done":
					previews.seen[index] = true
					item, ok := event["item"].(map[string]any)
					if !ok {
						fail(fmt.Errorf("Excel output item is missing"))
						return
					}
					if excelSelectedTransportCall(item, opts) && finished[index] != nil {
						fail(excelToolError("duplicate_tool_stage"))
						return
					}
					finished[index] = item
					if isTool(item) {
						if prior := native[index]; prior != nil && (!excelNativeIdentityEqual(prior["id"], item["id"]) || !excelNativeIdentityEqual(prior["call_id"], item["call_id"])) {
							fail(excelToolError("streamed_identity_mismatch"))
							return
						}
						native[index] = cloneExcelObject(item)
						field, _ := excelCallField(item)
						snapshot, _ := item[field].(string)
						if excelSelectedTransportCall(item, opts) {
							if previous, done := toolDone[index]; !done || previous != snapshot {
								fail(excelToolError("streamed_arguments_mismatch"))
								return
							}
						}
						if err := previews.observe(index, item, "", &snapshot, true); err != nil {
							fail(err)
							return
						}
						if err := flushPreviews(); err != nil {
							fail(err)
							return
						}
						continue
					}
				case "response.completed", "response.failed", "response.incomplete", "response.cancelled":
					if err := terminal(event, true); err != nil {
						fail(err)
					} else {
						_ = writer.Close()
					}
					return
				}
				if _, indexed := event["output_index"]; indexed {
					pending = append(pending, event)
					if err := flushPreviews(); err != nil {
						fail(err)
						return
					}
					continue
				}
				if err := emit(event, frame.event); err != nil {
					if outputWriteFailed {
						_ = writer.CloseWithError(err)
					} else {
						fail(err)
					}
					return
				}
			}
		}
	}()
	return body
}

// Only independently closed JSON code can recover an unfinished references
// container. The original observed stages remain separate from this candidate.
func (p *excelToolPreviews) jsonBlankCompletion(index int) (map[string]any, error) {
	s := p.states[index]
	if p.opts.Protocol != ExcelToolProtocolJSON || s == nil || s.parser == nil || s.calls[0] == nil || !excelToolDeclared(s.names[0], p.catalog) {
		return nil, excelToolError("incomplete_tool_call")
	}
	parser := s.parser
	if parser.failed || !parser.codeString || !parser.rawCodeClosed || parser.inner == nil || !parser.inner.complete || parser.inner.invalid || parser.outer.invalid {
		return nil, excelToolError("incomplete_tool_call")
	}
	values := cloneExcelObject(parser.outerValues)
	values["code"] = parser.code.String()
	if !parser.outer.complete {
		for _, key := range []string{"summary", "extended_summary", "code", "destructive"} {
			if _, exists := values[key]; !exists {
				return nil, excelToolError("incomplete_tool_call")
			}
		}
		if _, ok := values["destructive"].(bool); !ok || len(parser.outer.stack) == 0 {
			return nil, excelToolError("incomplete_tool_call")
		}
		root := parser.outer.stack[0]
		if root.kind != '{' || len(root.path) != 0 || root.key != "references" || len(root.seen) != 5 || !root.seen["references"] {
			return nil, excelToolError("incomplete_tool_call")
		}
		for _, key := range []string{"summary", "extended_summary", "code", "destructive"} {
			if !root.seen[key] {
				return nil, excelToolError("incomplete_tool_call")
			}
		}
		if len(parser.outer.stack) == 1 {
			if parser.outer.mode != 0 || root.state != 'v' && root.state != ',' {
				return nil, excelToolError("incomplete_tool_call")
			}
		} else {
			if parser.outer.stack[1].kind != '[' {
				return nil, excelToolError("incomplete_tool_call")
			}
			for _, frame := range parser.outer.stack[1:] {
				if len(frame.path) == 0 || frame.path[0] != "references" {
					return nil, excelToolError("incomplete_tool_call")
				}
			}
		}
		for key := range values {
			if key != "summary" && key != "extended_summary" && key != "code" && key != "destructive" && key != "references" {
				return nil, excelToolError("incomplete_tool_call")
			}
		}
		values["references"] = []any{}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	candidate := cloneExcelObject(s.native)
	candidate["arguments"], candidate["status"] = string(encoded), "completed"
	calls, _, err := decodeExcelToolBatch(candidate, p.catalog, p.opts)
	if err != nil || len(calls) != 1 {
		return nil, excelToolError("incomplete_tool_call")
	}
	field, _ := excelCallField(calls[0])
	if calls[0][field] != s.calls[0].text.String() {
		return nil, excelToolError("streamed_arguments_mismatch")
	}
	return candidate, nil
}

// Extension names alone do not authorize executable payloads. Check nested
// typed items as well, while leaving ordinary names and text untouched.
func excelExtensionHasToolData(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		typ, _ := value["type"].(string)
		if strings.HasSuffix(typ, "_call") || strings.HasSuffix(typ, "_call_output") || (typ == "function" || typ == "custom") && value["name"] != nil {
			return true
		}
		for key, child := range value {
			key = strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(key), "_", ""), "-", "")
			switch key {
			case "arguments", "input", "callid", "response", "tools", "tool", "toolname", "toolid", "toolcallid", "toolarguments", "toolinput", "toolcalls", "tooloutput", "toolresult", "toolnamespace", "toolschema", "toolparameters",
				"function", "functioncall", "functionname", "functionid", "functionarguments", "functioninput", "functioncallarguments", "customtoolcall", "customtoolcallinput":
				return true
			}
			if excelExtensionHasToolData(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if excelExtensionHasToolData(child) {
				return true
			}
		}
	}
	return false
}

// Resolve extension ownership against the complete native output, never arrival
// order. Unknown owners cannot authorize data on a successful response.
func excelStreamExtensionIndex(event map[string]any, output []any) (int, error) {
	index := -1
	if value, exists := event["output_index"]; exists {
		n, ok := excelNumericValue(value)
		if !ok || n < 0 || math.Trunc(n) != n || n >= float64(len(output)) {
			return 0, excelToolError("streamed_identity_mismatch")
		}
		index = int(n)
	}
	id, _ := event["item_id"].(string)
	if item, ok := event["item"].(map[string]any); ok {
		itemID, _ := item["id"].(string)
		if id != "" && id != itemID {
			return 0, excelToolError("streamed_identity_mismatch")
		}
		id = itemID
	}
	if index < 0 && id != "" {
		for i, value := range output {
			item, _ := value.(map[string]any)
			if item["id"] == id {
				if index >= 0 {
					return 0, excelToolError("duplicate_call_identity")
				}
				index = i
			}
		}
	}
	if index < 0 || index >= len(output) {
		return 0, excelToolError("invalid_native_identity")
	}
	item, ok := output[index].(map[string]any)
	if !ok || id != "" && item["id"] != id {
		return 0, excelToolError("streamed_identity_mismatch")
	}
	return index, nil
}

// Identity and argument previews are independent of completion. Selected
// transport completions require a validated successful turn; delivery commits replay.
type excelToolPreview struct {
	item      map[string]any
	index     int
	batch     bool
	text      strings.Builder
	done      bool
	validated map[string]any
}
type excelNativeCustomPreview struct {
	events    []map[string]any
	inputDone bool
	itemDone  map[string]any
}

type excelToolPreviewState struct {
	custom     *excelNativeCustomPreview
	markerName string
	localJSON  bool // Independently validated JSON code; only references were unfinished.
	direct     bool
	decoded    bool
	planParser *excelJSONTokens
	native     map[string]any
	parser     *excelTransportParser
	raw        strings.Builder
	width      int
	batch      bool
	names      map[int]string
	pending    map[excelArgumentKey][]string
	calls      map[int]*excelToolPreview
	validated  map[int]map[string]any
}
type excelToolPreviews struct {
	terminalValidated bool
	catalog           excelToolCatalog
	opts              excelToolOptions
	states            map[int]*excelToolPreviewState
	seen              map[int]bool
	closed            map[int]bool
	err               error
}

func newExcelToolPreviews(catalog excelToolCatalog, opts excelToolOptions) *excelToolPreviews {
	opts.jsonRawBindings = excelJSONRawCloneBindings(opts.jsonRawBindings)
	return &excelToolPreviews{catalog: catalog, opts: opts, states: map[int]*excelToolPreviewState{}, seen: map[int]bool{}, closed: map[int]bool{}}
}

// Native custom phases share preview indexing and replay reconciliation, but their
// business payloads are never reconstructed by the wrapped-transport codec.
func (p *excelToolPreviews) observeNativeCustom(index int, event map[string]any) error {
	typ, _ := event["type"].(string)
	item, _ := event["item"].(map[string]any)
	s := p.states[index]
	if typ == "response.output_item.added" {
		if s != nil {
			return excelToolError("duplicate_tool_stage")
		}
		if p.opts.toolsDisabled || !excelToolOutputAllowed(item, p.catalog, p.opts) {
			return excelToolError("catalog_mismatch")
		}
		name, _, err := excelResolveNativeCustomTool(item, p.catalog, p.opts)
		if err != nil {
			return err
		}
		if err := excelValidateNativeCustomIdentity(item, true); err != nil {
			return err
		}
		if item["status"] != "in_progress" || item["input"] != "" {
			return excelToolError("streamed_arguments_mismatch")
		}
		if !p.opts.parallel && len(p.states) != 0 {
			return excelToolError("multiple_calls")
		}
		if err := p.checkIdentity(index, item); err != nil {
			return err
		}
		s = &excelToolPreviewState{custom: &excelNativeCustomPreview{}, direct: true, native: cloneExcelObject(item), width: 1, names: map[int]string{0: name}, calls: map[int]*excelToolPreview{0: {item: cloneExcelObject(item), index: index}}, validated: map[int]map[string]any{}}
		p.states[index], p.seen[index] = s, true
	} else if s == nil || s.custom == nil || s.custom.itemDone != nil {
		return excelToolError("incomplete_tool_call")
	}
	if s.custom == nil {
		return excelToolError("call_type_mismatch")
	}
	if value, exists := event["item_id"]; exists && !excelNativeIdentityEqual(value, s.native["id"]) {
		return excelToolError("streamed_identity_mismatch")
	}
	for _, key := range []string{"name", "namespace", "call_id"} {
		if value, exists := event[key]; exists && !excelNativeIdentityEqual(value, s.native[key]) {
			return excelToolError("streamed_identity_mismatch")
		}
	}
	if item != nil {
		for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
			if !excelNativeIdentityEqual(item[key], s.native[key]) {
				return excelToolError("streamed_identity_mismatch")
			}
		}
	}
	switch typ {
	case "response.output_item.added":
	case "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		if _, exists := event["item_id"]; !exists {
			return excelToolError("invalid_native_identity")
		}
		if s.custom.inputDone {
			return excelToolError("duplicate_tool_stage")
		}
		if typ == "response.custom_tool_call_input.delta" {
			text, ok := event["delta"].(string)
			if !ok {
				return excelToolError("custom_input_type")
			}
			if len(text) > excelToolClientMaxBytes-s.raw.Len() {
				return excelToolError("client_arguments_size_limit")
			}
			s.raw.WriteString(text)
		} else {
			text, ok := event["input"].(string)
			if !ok || text != s.raw.String() {
				return excelToolError("streamed_arguments_mismatch")
			}
			s.custom.inputDone = true
		}
	case "response.output_item.done":
		if !s.custom.inputDone || item["status"] != "completed" || item["input"] != s.raw.String() {
			return excelToolError("streamed_arguments_mismatch")
		}
		call, err := decodeExcelToolMember(item, nil, p.catalog, p.opts, 0, false)
		if err != nil {
			return err
		}
		s.custom.itemDone, s.validated[0] = call, call
	default:
		return excelToolError("call_type_mismatch")
	}
	s.custom.events = append(s.custom.events, cloneExcelObject(event))
	return nil
}

func (p *excelToolPreviews) checkIdentity(index int, item map[string]any) error {
	for prior, state := range p.states {
		if prior == index {
			continue
		}
		candidates := []map[string]any{state.native}
		for _, preview := range state.calls {
			candidates = append(candidates, preview.item)
		}
		for _, candidate := range candidates {
			for _, key := range []string{"id", "call_id"} {
				if value, ok := item[key].(string); ok && value != "" && candidate[key] == value {
					return excelToolError("duplicate_call_identity")
				}
			}
		}
	}
	return nil
}

func (p *excelToolPreviews) validateNativeCustomTerminal(output []any) error {
	for index, state := range p.states {
		if state.custom == nil {
			continue
		}
		if index >= len(output) || state.custom.itemDone == nil || !state.custom.inputDone || !excelJSONEqual(state.custom.itemDone, output[index]) {
			return excelToolError("incomplete_tool_call")
		}
	}
	for _, value := range output {
		if item, ok := value.(map[string]any); ok && item["type"] == "custom_tool_call" {
			if err := excelValidateNativeCustomIdentity(item, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *excelToolPreviews) observe(index int, item map[string]any, fragment string, snapshot *string, done bool) (resultErr error) {
	previous := p.err
	if p.opts.dashboard.ctx != nil {
		defer func() {
			err := resultErr
			if err == nil && previous == nil {
				err = p.err
			}
			if err == nil {
				return
			}
			raw := excelDashboardNativePayload(item)
			if snapshot != nil {
				raw = *snapshot
			}
			var name string
			if state := p.states[index]; state != nil {
				if item == nil {
					item = state.native
				}
				if raw == nil {
					raw = state.raw.String()
				}
				name = state.names[0]
			}
			evidence := p.opts.dashboardCall(item, name)
			evidence.report("stream_tool", "/arguments", raw, err)
			evidence.snapshot(p.opts.Protocol, raw, nil)
		}()
	}
	p.seen[index] = true
	if done && item != nil {
		if status, _ := item["status"].(string); status != "" && status != "completed" {
			return excelToolError("incomplete_tool_call")
		}
	}
	s := p.states[index]
	if s == nil {
		if item == nil {
			return excelToolParseError{err: excelToolError("invalid_native_identity")}
		}
		s = &excelToolPreviewState{native: cloneExcelObject(item), width: -1, names: map[int]string{}, pending: map[excelArgumentKey][]string{}, calls: map[int]*excelToolPreview{}, validated: map[int]map[string]any{}}
		if item["type"] == "function_call" && excelTransportName(excelCallQualifiedName(item)) {
			parserOptions := p.opts
			parserOptions.dashboard = p.opts.dashboardCall(s.native, "")
			parserOptions.dashboard.preview = true
			s.parser = newExcelTransportParserWithOptions(parserOptions)
			if parserOptions.dashboard.ctx != nil {
				s.parser.readDashboardPayload = s.raw.String
			}
			s.width = 1
		} else {
			name, spec, err := excelResolveDirectTool(item, p.catalog, p.opts)
			if err == nil && !p.opts.toolsDisabled {
				typ := spec.kind
				s.direct = true
				s.width = 1
				s.names[0] = name
				if name == "update_plan" && typ == "function" && item["name"] == "update_plan" && excelToolDeclared(name, p.catalog) {
					s.planParser = &excelJSONTokens{}
				}
			}
		}
		p.states[index] = s
	} else if item != nil {
		for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
			if !excelNativeIdentityEqual(item[key], s.native[key]) {
				return excelToolParseError{err: excelToolError("streamed_identity_mismatch")}
			}
		}
	}
	if snapshot != nil {
		if s.markerName != "" {
			var outer map[string]any
			if decodeExcelToolJSON([]byte(*snapshot), &outer) == nil {
				summary, _ := outer["summary"].(string)
				_, markerName, _, err := excelParseJSONRawMarker(summary)
				if err != nil || markerName != s.markerName {
					return excelToolError("streamed_identity_mismatch")
				}
			}
		}
		if !strings.HasPrefix(*snapshot, s.raw.String()) {
			return excelToolParseError{err: excelToolError("streamed_arguments_mismatch")}
		}
		fragment = (*snapshot)[s.raw.Len():]
	}
	if fragment != "" {
		s.raw.WriteString(fragment)
		if s.parser != nil {
			s.parser.feed(fragment)
			for _, event := range s.parser.drainEvents() {
				if p.err != nil {
					break
				}
				switch event.kind {
				case "name":
					name := event.text
					if s.parser.jsonRaw {
						s.markerName = name
						var err error
						name, _, err = excelResolveJSONRawTool(name, s.parser.mode, p.catalog, p.opts)
						if err != nil {
							p.err = err
							break
						}
					}
					s.names[event.member] = name
				case "delta":
					key := excelArgumentKey{event.member, event.field}
					s.pending[key] = append(s.pending[key], event.text)
				case "member_done":
					var envelope any = event.envelope
					if event.rawEnvelope != nil {
						envelope = event.rawEnvelope
					}
					options := p.opts
					options.dashboard.preview = true
					native := s.native
					if options.dashboard.ctx != nil {
						native = cloneExcelObject(native)
						native["arguments"] = s.raw.String()
					}
					call, err := decodeExcelToolMember(native, envelope, p.catalog, options, event.member, s.batch)
					if err != nil {
						p.err = excelToolParseError{err: err}
						break
					}
					if !p.opts.parallel && len(p.states) > 1 {
						p.err = excelToolParseError{err: excelToolError("multiple_calls")}
						break
					}
					s.validated[event.member] = call
					s.names[event.member] = excelCallQualifiedName(call)
				case "width":
					s.width = event.width
				case "error":
					p.err = event.err
				}
			}
			clear(s.parser.names)
			clear(s.parser.arguments)
		} else if s.direct {
			field, _ := excelCallField(s.native)
			if s.planParser != nil {
				s.planParser.feed(fragment)
			} else {
				key := excelArgumentKey{0, field}
				s.pending[key] = append(s.pending[key], fragment)
			}
		}
	}
	if s.planParser != nil && s.planParser.complete && !s.planParser.invalid && !s.decoded {
		copy := cloneExcelObject(s.native)
		copy["arguments"] = s.raw.String()
		if call, err := decodeExcelDirectCall(copy, p.catalog); err == nil {
			s.pending[excelArgumentKey{0, "arguments"}] = []string{call["arguments"].(string)}
			s.decoded = true
		}
	}
	if done && s.parser == nil {
		copy := cloneExcelObject(s.native)
		field, _ := excelCallField(copy)
		copy[field] = s.raw.String()
		options := p.opts
		options.dashboard.preview = true
		call, err := decodeExcelToolMember(copy, nil, p.catalog, options, 0, false)
		if err != nil {
			p.err = err
			return nil
		}
		if !p.opts.parallel && len(p.states) > 1 {
			p.err = excelToolError("multiple_calls")
			return nil
		}
		s.validated[0] = call
	}
	if snapshot != nil && s.parser != nil && !s.decoded && p.err == nil {
		copy := cloneExcelObject(s.native)
		copy["arguments"] = *snapshot
		// Probes discover complete snapshots; member and terminal validation record failures.
		probeOptions := p.opts
		probeOptions.dashboard = excelDashboardEvidence{}
		if _, decodeErr := excelDecodeToolOuter(copy, probeOptions); decodeErr == nil {
			s.width = 1
			calls, _, callErr := decodeExcelToolBatch(copy, p.catalog, probeOptions)
			if callErr == nil {
				for member, call := range calls {
					s.validated[member] = call
					if s.calls[member] == nil {
						name := excelCallQualifiedName(call)
						if old, ok := s.names[member]; !ok || strings.TrimPrefix(old, "codex_client__") != name {
							delete(s.pending, excelArgumentKey{member, "arguments"})
							delete(s.pending, excelArgumentKey{member, "input"})
							field, _ := excelCallField(call)
							s.pending[excelArgumentKey{member, field}] = []string{call[field].(string)}
						}
						s.names[member] = name
					}
				}
				s.decoded = true
			}
		}
	}
	return nil
}
func excelCallField(call map[string]any) (string, string) {
	if call["type"] == "custom_tool_call" {
		return "input", "response.custom_tool_call_input"
	}
	return "arguments", "response.function_call_arguments"
}
func (p *excelToolPreviews) events() []map[string]any {
	if p.opts.toolsDisabled {
		return nil
	}
	indices := make([]int, 0, len(p.states))
	for i := range p.states {
		indices = append(indices, i)
	}
	sort.Ints(indices)
	var events []map[string]any
	for position, index := range indices {
		s := p.states[index]
		if (!p.opts.parallel && (s.batch || position > 0)) || (s.parser == nil && !s.direct) {
			break
		}
		base, ready := p.offset(index)
		if !ready {
			break
		}
		if s.custom != nil {
			if !p.terminalValidated && !excelToolDeclared(s.names[0], p.catalog) || p.opts.deferToolPreviews && s.validated[0] == nil {
				break
			}
			preview := s.calls[0]
			preview.index = base
			for _, event := range s.custom.events {
				event["output_index"] = base
				if event["type"] == "response.custom_tool_call_input.delta" {
					preview.text.WriteString(event["delta"].(string))
				}
				if event["type"] == "response.output_item.done" {
					preview.done, preview.validated = true, s.custom.itemDone
				}
				events = append(events, event)
			}
			s.custom.events = nil
			continue
		}
		members := make([]int, 0, len(s.names))
		for member := range s.names {
			members = append(members, member)
		}
		sort.Ints(members)
		for _, member := range members {
			if p.opts.deferToolPreviews && s.validated[member] == nil {
				break
			}
			name := s.names[member]
			if !excelToolDeclared(name, p.catalog) {
				// Extra tools have no schema to justify a public prefix. The
				// successful terminal publishes their fully validated mapped call.
				continue
			}
			mode := excelTransportJSONEnvelope
			if s.parser != nil {
				mode = s.parser.mode
			}
			if s.calls[member] != nil {
				events = append(events, p.memberEvents(s, member)...)
				continue
			}
			spec, ok := p.catalog[name]
			typ := spec.kind
			if !ok || (typ != "function" && typ != "custom") || typ == "function" && excelTransportName(name) {
				continue
			}
			if err := p.opts.validateChoice(name, typ); err != nil {
				p.err = err
				return events
			}
			if mode == excelTransportCustom && spec.kind != "custom" || mode == excelTransportRAWFunction && spec.kind != "function" {
				p.err = excelToolError("raw_transport_mismatch")
				return events
			}
			id := excelClientItemID(s.native, typ == "custom")
			callID, _ := s.native["call_id"].(string)
			if id == "" || strings.TrimSpace(callID) == "" {
				continue
			}
			item := map[string]any{"type": "function_call", "name": name, "id": id, "call_id": callID, "status": "in_progress"}
			if typ == "custom" {
				item["type"] = "custom_tool_call"
			}
			field, _ := excelCallField(item)
			item[field] = ""
			if err := excelApplyCallIdentity(s.native, item, spec, !s.direct, s.batch, mode); err != nil {
				p.err = err
				return events
			}
			if err := p.checkIdentity(index, item); err != nil {
				p.err = err
				return events
			}
			preview := &excelToolPreview{item: item, index: base + member, batch: s.batch}
			s.calls[member] = preview
			events = append(events, map[string]any{"type": "response.output_item.added", "output_index": preview.index, "item": cloneExcelObject(item)})
			events = append(events, p.memberEvents(s, member)...)
		}
		if s.width < 0 {
			break
		}
	}
	return events
}

// offset never guesses the width of an earlier transport or an unseen item.
func (p *excelToolPreviews) offset(index int) (int, bool) {
	// Selected transports are one-to-one; their native output index is final.
	if !p.opts.deferToolPreviews {
		return index, true
	}
	base := index
	for i := 0; i < index; i++ {
		if !p.seen[i] {
			return 0, false
		}
		if s := p.states[i]; s != nil {
			if s.width < 0 {
				return 0, false
			}
			base += s.width - 1
			if p.opts.deferToolPreviews {
				for member := 0; member < s.width; member++ {
					if s.calls[member] == nil || !s.calls[member].done {
						return 0, false
					}
				}
			}
		} else if !p.closed[i] {
			return 0, false
		}
	}
	return base, true
}

func (p *excelToolPreviews) memberEvents(s *excelToolPreviewState, member int) []map[string]any {
	preview := s.calls[member]
	field, event := excelCallField(preview.item)
	key := excelArgumentKey{member, field}
	text := strings.Join(s.pending[key], "")
	delete(s.pending, key)
	var events []map[string]any
	if preview.done {
		if text != "" {
			p.err = excelToolError("streamed_arguments_mismatch")
		}
		return events
	}
	if text != "" {
		preview.text.WriteString(text)
		events = append(events, map[string]any{"type": event + ".delta", "output_index": preview.index, "item_id": preview.item["id"], "delta": text})
	}
	if validated := s.validated[member]; validated != nil && (s.direct || p.terminalValidated) {
		call := cloneExcelObject(validated)
		for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
			if !excelNativeIdentityEqual(call[key], preview.item[key]) {
				p.err = excelToolError("streamed_identity_mismatch")
				return events
			}
		}
		want, _ := call[field].(string)
		have := preview.text.String()
		if strings.HasPrefix(want, have) {
			if len(want) > len(have) {
				suffix := want[len(have):]
				preview.text.WriteString(suffix)
				events = append(events, map[string]any{"type": event + ".delta", "output_index": preview.index, "item_id": call["id"], "delta": suffix})
			}
		} else {
			if !s.direct {
				p.err = excelToolError("streamed_arguments_mismatch")
				return events
			}
			var a, b any
			if field != "arguments" || decodeExcelToolJSON([]byte(have), &a) != nil || decodeExcelToolJSON([]byte(want), &b) != nil || !excelJSONEqual(a, b) {
				p.err = excelToolError("streamed_arguments_mismatch")
				return events
			}
		}
		call[field] = preview.text.String()
		call["status"] = "completed"
		preview.validated, preview.done = call, true
		events = append(events, map[string]any{"type": event + ".done", "output_index": preview.index, "item_id": call["id"], field: call[field]}, map[string]any{"type": "response.output_item.done", "output_index": preview.index, "item": call})
	}
	return events
}

func (p *excelToolPreviews) reconcile(output, mapped []any, offsets []int, records map[string]map[string]any) error {
	for index, s := range p.states {
		if index < 0 || index >= len(output) {
			return fmt.Errorf("Excel terminal is missing a native tool item")
		}
		native, ok := output[index].(map[string]any)
		if !ok {
			return fmt.Errorf("Excel invalid terminal tool")
		}
		for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
			if !excelNativeIdentityEqual(native[key], s.native[key]) {
				return excelToolError("streamed_identity_mismatch")
			}
		}
		end := len(mapped)
		if index+1 < len(offsets) {
			end = offsets[index+1]
		}
		for member, preview := range s.calls {
			at := offsets[index] + member
			if at >= end || at != preview.index {
				return fmt.Errorf("Excel streamed tool index mismatch")
			}
			call, ok := mapped[at].(map[string]any)
			if !ok {
				return fmt.Errorf("Excel invalid streamed tool")
			}
			record := records[call["call_id"].(string)]
			if record == nil || (record["batch"] == true) != preview.batch {
				return fmt.Errorf("Excel streamed tool batch mismatch")
			}
			for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
				if !excelNativeIdentityEqual(call[key], preview.item[key]) {
					return excelToolError("streamed_identity_mismatch")
				}
			}
			field, _ := excelCallField(call)
			text := preview.text.String()
			if text != "" {
				if !s.direct && text != call[field] {
					return excelToolError("streamed_arguments_mismatch")
				}
				if field == "arguments" {
					var a, b any
					if decodeExcelToolJSON([]byte(text), &a) != nil || decodeExcelToolJSON([]byte(call[field].(string)), &b) != nil || !excelJSONEqual(a, b) {
						return excelToolError("streamed_arguments_mismatch")
					}
				} else if text != call[field] {
					return excelToolError("streamed_arguments_mismatch")
				}
				call[field] = text // Preserve the already-published wire spelling.
			}
		}
	}
	return nil
}
func (p *excelToolPreviews) at(index int) *excelToolPreview {
	for _, s := range p.states {
		for _, call := range s.calls {
			if call.index == index {
				return call
			}
		}
	}
	return nil
}
func (p *excelToolPreviews) failureIndex(index int) int {
	shift := 0
	for old, s := range p.states {
		if old >= index {
			continue
		}
		width := max(1, s.width)
		for member := range s.calls {
			width = max(width, member+1)
		}
		shift += width - 1
	}
	return index + shift
}

func excelNumericValue(v any) (float64, bool) {
	var n float64
	switch v := v.(type) {
	case json.Number:
		var err error
		n, err = v.Float64()
		if err != nil {
			return 0, false
		}
	case float64:
		n = v
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}
func excelNumber(v any) float64 { n, _ := excelNumericValue(v); return n }
func excelUsagePresent(usage map[string]any) bool {
	_, err := excelExactUsage(usage)
	return err == nil
}
func excelUsage(usage map[string]any) OpenAIUsage {
	result, _ := excelExactUsage(usage)
	return result
}
