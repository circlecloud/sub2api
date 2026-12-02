package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
)

type excelBufferedPublication struct {
	previews  *excelToolPreviews
	announced map[int]bool
	completed map[int]map[string]any
	started   bool
	indices   []int
}

// Only this path may publish a hidden round. Reading and validation never
// authorize replay; the HTTP owner confirms the staged delivery transaction.
func newExcelBufferedRepairBody(ctx context.Context, source io.ReadCloser, catalog excelToolCatalog, scope string, keepalive time.Duration, requireTruncationUsage bool, opts excelToolOptions) *excelStreamBody {
	ctx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	body := &excelStreamBody{PipeReader: reader, source: source, cancel: cancel, done: make(chan struct{}), state: &excelStreamState{declared: cloneExcelTools(opts.declared)}, bufferedProtocolRepair: true}
	runtime := opts.runtime
	body.retryWait = runtime.wait
	hardTimeout := runtime.hardTimeout
	if hardTimeout < 2*time.Minute {
		hardTimeout = 2 * time.Minute
	}
	if runtime.keepalive > 0 {
		keepalive = runtime.keepalive
	}
	if keepalive <= 0 || keepalive > 15*time.Second {
		keepalive = 15 * time.Second
	}
	blankLimit := runtime.settings.BlankDeltaThreshold
	if blankLimit < 1 || blankLimit > 10000 {
		blankLimit = defaultOpenAIExcelSettings().BlankDeltaThreshold
	}
	readOptions := excelHiddenReadOptions{Protocol: opts.Protocol, BlockUpstreamIDE: opts.blockUpstreamIDE, HardDeadline: time.Now().Add(hardTimeout), HardTimeout: hardTimeout, ActivityTimeout: 2 * time.Minute, BlankLimit: blankLimit, AllowTruncated: true}
	type outcome struct {
		round *excelHiddenRound
		err   error
	}
	type previewBatch struct {
		events []map[string]any
		ack    chan error
	}
	previews := make(chan previewBatch, 1)
	var publishedPrefix atomic.Bool
	publishedItems := map[int]bool{}
	var observer *excelSelectedToolObserver
	var repairTargets []int
	var fixedResponse map[string]any
	if len(catalog) > 0 && !opts.toolsDisabled {
		readOptions.OnStart = func(evidence excelDashboardEvidence) {
			observed := opts
			observed.dashboard = evidence
			observer = newExcelSelectedToolObserver(catalog, observed, repairTargets, fixedResponse)
		}
		readOptions.OnEvent = func(readCtx context.Context, event map[string]any) error {
			events, _ := observer.observe(event)
			if len(events) == 0 || opts.suppressFailedToolRetention {
				return nil
			}
			batch := previewBatch{events: events, ack: make(chan error, 1)}
			select {
			case previews <- batch:
			case <-readCtx.Done():
				return readCtx.Err()
			}
			select {
			case err := <-batch.ack:
				return err
			case <-readCtx.Done():
				return readCtx.Err()
			}
		}
		readOptions.ValidationError = func() error {
			if observer != nil {
				return observer.err
			}
			return nil
		}
	}
	completed := make(chan outcome, 1)
	setSource := func(next io.ReadCloser) {
		body.sourceMu.Lock()
		body.source = next
		body.sourceMu.Unlock()
	}
	remember := func(round *excelHiddenRound) {
		if round != nil {
			if usage := excelConfirmedUsageProjection(round.Usage); usage != nil {
				body.state.mu.Lock()
				body.state.usage = usage
				body.state.mu.Unlock()
			}
		}
	}
	go func() {
		var round *excelHiddenRound
		var err error
		originalCtx, originalCancel := context.WithDeadline(ctx, readOptions.HardDeadline)
		defer originalCancel()
		current := source
		originalReadOptions := readOptions
		originalReadOptions.RetryBareError = func(event map[string]any) bool {
			return runtime.retry != nil && excelImmediateSSEErrorRetry(event, runtime.settings)
		}
		for {
			round, err = excelReadHiddenRound(originalCtx, current, originalReadOptions)
			remember(round)
			if round == nil || round.RetryEvent == nil {
				break
			}
			event := round.RetryEvent
			round.dashboard.diagnostic().report("stream_retry", "", event, fmt.Errorf("Excel upstream returned %v", event["type"]))
			headers, matched := excelRetrySSEHeaders(event, runtime.settings.RetrySSEErrorCodes)
			if event["type"] == "error" && matched {
				event = excelSSEErrorFailureEvent(event, nil)
				round.RetryEvent = event
				headers, matched = excelRetrySSEHeaders(event, runtime.settings.RetrySSEErrorCodes)
			}
			payload, _ := json.Marshal(event)
			var explicit *excelRetryHTTPError
			if status, ok := openAIExplicitStreamFailureStatus(payload); ok {
				headers = make(http.Header)
				if runtime.headers != nil {
					headers = runtime.headers()
				}
				response, _ := event["response"].(map[string]any)
				detail, _ := response["error"].(map[string]any)
				for key, values := range excelSafeRetryHeaders(event, response, detail) {
					headers[key] = values
				}
				explicit = &excelRetryHTTPError{status: status, headers: headers, body: openAIStreamFailedEventPassthroughBody(payload, "")}
				matched = excelRetryHTTPStatus(status, runtime.settings.RetryStatusCodes)
			}
			if retryable, known := excelResponseRetryable(event); known {
				matched = retryable
			}
			if excelQuotaExhausted(event) {
				matched = false
				body.state.mu.Lock()
				body.state.quotaDetail = excelSafeErrorDetail(event)
				body.state.mu.Unlock()
			}
			if !matched || len(runtime.settings.RetryIntervals) == 0 || round.ReplayForbidden || round.BusinessSeen || round.NativeExecution || len(round.Usage) > 0 || runtime.retry == nil {
				if explicit != nil {
					err = explicit
				}
				break
			}
			// The hidden reader has closed and retired the original frame reader.
			var diagnosticHeaders http.Header
			if runtime.headers != nil {
				diagnosticHeaders = runtime.headers()
			}
			var finishDiagnostic func(bool)
			if runtime.diagnose != nil {
				finishDiagnostic = runtime.diagnose(http.StatusOK, diagnosticHeaders, excelFailureDiagnosticBody(event), nil)
			}
			next, retryErr := runtime.retry(originalCtx, headers)
			if finishDiagnostic != nil {
				finishDiagnostic(next != nil || retryErr != nil)
			}
			if retryErr != nil {
				err = retryErr
				// This round is historical; the final reconnect owns the failure.
				round.RetryEvent = nil
				break
			}
			if next == nil {
				if explicit != nil {
					err = explicit
				}
				break
			}
			setSource(next)
			current = next
		}
		if err == nil {
			err = originalCtx.Err()
		}
		if err == nil && round != nil && round.Terminal == "response.completed" {
			observed := opts
			observed.dashboard = round.dashboard
			_, _, _, validationErr := prepareExcelOutput(round.Output, catalog, observed)
			if readOptions.ValidationError != nil {
				if observed := readOptions.ValidationError(); observed != nil {
					validationErr = observed
				}
			}
			if deadlineErr := originalCtx.Err(); deadlineErr != nil {
				completed <- outcome{round, deadlineErr}
				return
			}
			originalCancel()
			if validationErr != nil {
				var unknown excelUnknownToolWrapperError
				if publishedPrefix.Load() || runtime.protocolRepair == nil || (!excelFormatRepairError(validationErr) && !errors.As(validationErr, &unknown)) {
					err = validationErr
				} else {
					repairTargets, fixedResponse = nil, nil
					if !errors.As(validationErr, &unknown) {
						for index, value := range round.Output {
							item, _ := value.(map[string]any)
							if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
								repairTargets = append(repairTargets, index)
							}
						}
						fixedResponse = round.Response
					}
					var prepared []byte
					if runtime.preparedBody != nil {
						prepared = runtime.preparedBody()
					}
					round, err = excelRepairProtocol(ctx, round, validationErr, excelProtocolRepairConfig{PreparedBody: prepared, Catalog: catalog, Options: observed, Request: runtime.protocolRepair, ReadOptions: readOptions, CanRepair: func() bool { return !publishedPrefix.Load() }})
					remember(round)
				}
			}
		}
		completed <- outcome{round, err}
	}()
	go func() {
		defer close(body.done)
		defer cancel()
		defer body.closeSource()
		var sequence int
		var emittedBytes int64
		publishedTools := map[int]map[string]any{}
		var terminalExtensions []excelStreamExtension
		emitEvent := func(event map[string]any, eventName string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			event = opts.publicExcelEnvelope(event, publishedTools)
			if eventName == "" {
				eventName, _ = event["type"].(string)
			}
			event["sequence_number"] = sequence
			sequence++
			encoded, err := json.Marshal(event)
			if err != nil {
				return err
			}
			wire := fmt.Sprintf("event: %s\ndata: %s\n\n", eventName, encoded)
			emittedBytes += int64(len(wire))
			if event["type"] == "response.completed" {
				body.terminalEnd.Store(emittedBytes)
			}
			_, err = io.WriteString(writer, wire)
			if err == nil && event["type"] == "response.output_item.done" && !opts.suppressFailedToolRetention && observer != nil {
				if item, ok := event["item"].(map[string]any); ok && item["type"] == "custom_tool_call" && item["status"] == "completed" && excelToolOutputAllowed(item, catalog, opts) {
					for _, state := range observer.previews.states {
						if state.custom != nil && state.native["id"] == item["id"] && state.native["call_id"] == item["call_id"] {
							publishedTools[int(excelNumber(event["output_index"]))] = cloneExcelObject(item)
							break
						}
					}
				}
			}
			if err == nil && runtime.observeOutput != nil {
				kind, _ := event["type"].(string)
				runtime.observeOutput(encoded, kind)
			}
			return err
		}
		emit := func(event map[string]any) error {
			if event["type"] == "response.completed" {
				for _, saved := range terminalExtensions {
					if err := emitEvent(saved.event, saved.eventName); err != nil {
						return err
					}
				}
				terminalExtensions = nil
			}
			return emitEvent(event, "")
		}
		retainedOutput := func(items map[int]map[string]any) ([]any, []int) {
			indices := make([]int, 0, len(items))
			for index := range items {
				indices = append(indices, index)
			}
			sort.Ints(indices)
			output := make([]any, 0, len(indices))
			for _, index := range indices {
				output = append(output, cloneExcelObject(items[index]))
			}
			return output, indices
		}
		var upstreamFailure map[string]any
		var failureToolsPresent bool
		fail := func(err error) {
			body.confirmDelivery(false)
			if IsModelRouterBlocked(err) {
				body.state.mu.Lock()
				body.state.err = err
				body.state.mu.Unlock()
				_ = writer.CloseWithError(err)
				return
			}
			detail, _ := excelPublicFailure(nil, false)
			output, _ := retainedOutput(publishedTools)
			response := map[string]any{"status": "failed", "output": output, "error": detail, "retryable": false}
			var httpErr *excelRetryHTTPError
			if errors.As(err, &httpErr) {
				var payload map[string]any
				_ = json.Unmarshal(httpErr.body, &payload)
				detail = excelPublicHTTPErrorDetail(httpErr.status, payload)
				detail["status_code"] = httpErr.status
				response["error"] = detail
				if retryable, known := excelResponseRetryable(payload); known {
					response["retryable"] = retryable
				}
			}
			if upstreamFailure != nil && httpErr == nil {
				response["error"] = excelSafeErrorDetail(upstreamFailure)
				if retryable, known := excelResponseRetryable(upstreamFailure); known {
					response["retryable"] = retryable
				}
				if excelQuotaExhausted(upstreamFailure) {
					excelForbidReplay(response)
				}
			}
			if publishedPrefix.Load() {
				excelMarkPartialFailure(response)
			}
			body.state.mu.Lock()
			body.state.err = err
			body.state.gatewayFailure = upstreamFailure == nil && excelGatewayFailure(err)
			if errors.As(err, &httpErr) {
				body.state.finalHTTPError = httpErr
				body.state.diagnosticBody = append([]byte(nil), httpErr.body...)
			} else if upstreamFailure != nil {
				body.state.diagnosticBody = excelFailureDiagnosticBody(upstreamFailure)
			}
			if body.state.usage != nil {
				response["usage"] = cloneExcelObject(body.state.usage)
			}
			if failureToolsPresent {
				response["tools"] = cloneExcelTools(opts.declared)
			}
			public := opts.publicExcelEnvelope(map[string]any{"type": "response.failed", "response": response}, publishedTools)
			body.state.terminal, body.state.response = "response.failed", cloneExcelObject(public["response"].(map[string]any))
			body.state.mu.Unlock()
			_ = emit(public)
			_ = writer.CloseWithError(err)
		}
		ticker := time.NewTicker(keepalive)
		defer ticker.Stop()
		var result outcome
	waiting:
		for {
			select {
			case batch := <-previews:
				var emitErr error
				for _, event := range batch.events {
					if emitErr = emit(event); emitErr != nil {
						break
					}
					typ, _ := event["type"].(string)
					if typ == "response.output_item.added" {
						publishedItems[int(excelNumber(event["output_index"]))] = true
					}
					if typ == "response.output_item.added" || typ == "response.function_call_arguments.delta" || typ == "response.custom_tool_call_input.delta" {
						publishedPrefix.Store(true)
					}
				}
				batch.ack <- emitErr
				if emitErr != nil {
					cancel()
					body.closeSource()
					result = <-completed
					remember(result.round)
					fail(emitErr)
					return
				}
			case result = <-completed:
				break waiting
			case <-ctx.Done():
				body.closeSource()
				result = <-completed
				remember(result.round)
				fail(ctx.Err())
				return
			case <-ticker.C:
				wire := ": keepalive\n\n"
				emittedBytes += int64(len(wire))
				if _, err := io.WriteString(writer, wire); err != nil {
					cancel()
					body.closeSource()
					result = <-completed
					remember(result.round)
					fail(err)
					return
				}
			}
		}
		if result.round != nil {
			_, failureToolsPresent = result.round.Response["tools"]
		}
		if result.err != nil {
			if result.round != nil {
				upstreamFailure = result.round.RetryEvent
			}
			fail(result.err)
			return
		}
		if result.round == nil || result.round.Response == nil {
			fail(fmt.Errorf("Excel hidden round is missing its terminal"))
			return
		}
		round := result.round
		response := cloneExcelObject(round.Response)
		var diagnosticBody []byte
		if round.Terminal != "response.completed" {
			diagnosticBody = excelFailureDiagnosticBody(map[string]any{"response": response})
		}
		opts.restoreExcelEnvelope(response)
		if excelUsagePresent(round.Usage) {
			response["usage"] = cloneExcelObject(round.Usage)
		}
		var mapped []any
		var records map[string]map[string]any
		var offsets []int
		publication := excelBufferedPublication{started: publishedPrefix.Load(), announced: publishedItems, completed: publishedTools}
		if publication.started && observer != nil {
			publication.previews = observer.previews
		}
		var finish func(bool)
		var err error
		if round.Terminal == "response.completed" {
			publicationOptions := opts
			publicationOptions.dashboard = excelDashboardEvidence{}
			mapped, records, offsets, err = prepareExcelOutput(round.Output, catalog, publicationOptions)
			if err != nil {
				fail(err)
				return
			}
			for _, saved := range round.Extensions {
				extension := cloneExcelObject(saved.event)
				_, indexed := extension["output_index"]
				_, identified := extension["item_id"]
				_, itemPresent := extension["item"]
				if indexed || identified || itemPresent {
					index, extensionErr := excelStreamExtensionIndex(extension, round.Output)
					if extensionErr != nil {
						fail(extensionErr)
						return
					}
					extension["output_index"] = offsets[index]
					item := round.Output[index].(map[string]any)
					if excelToolOutput(item) && item["type"] != "web_search_call" {
						end := len(mapped)
						if index+1 < len(offsets) {
							end = offsets[index+1]
						}
						if end-offsets[index] != 1 {
							fail(excelToolError("streamed_identity_mismatch"))
							return
						}
						call := mapped[offsets[index]].(map[string]any)
						extension["item_id"] = call["id"]
						if itemPresent {
							extension["item"] = cloneExcelObject(call)
						}
					}
				}
				terminalExtensions = append(terminalExtensions, excelStreamExtension{event: extension, eventName: saved.eventName})
			}
			if publication.started {
				if observer == nil {
					fail(excelToolError("streamed_identity_mismatch"))
					return
				}
				if observer.err != nil {
					fail(observer.err)
					return
				}
				if err = observer.remap(); err != nil {
					fail(err)
					return
				}
				if err = observer.previews.reconcile(round.Output, mapped, offsets, records); err != nil {
					fail(err)
					return
				}
			}
			if !excelUsagePresent(round.Usage) {
				fail(fmt.Errorf("Excel completed response is missing valid usage"))
				return
			}
			if err = ctx.Err(); err == nil {
				finish, err = excelToolReplay.beginBatch(scope, records)
			}
			if err != nil {
				fail(err)
				return
			}
			body.stageReplay(finish)
		} else {
			// Failed snapshots cannot authorize tools. Retain only completed calls
			// already delivered, alongside the existing passive output contract.
			retained := make(map[int]map[string]any, len(publishedTools))
			for index, item := range publishedTools {
				retained[index] = item
			}
			for sourceIndex, raw := range round.Output {
				item, ok := raw.(map[string]any)
				if ok && retained[sourceIndex] == nil && !excelToolOutput(item) && excelToolOutputAllowed(item, catalog, opts) {
					retained[sourceIndex] = item
				}
			}
			var indices []int
			mapped, indices = retainedOutput(retained)
			if publication.started {
				publication.indices = indices
			}
			if requireTruncationUsage && round.Terminal == "response.incomplete" {
				if details, ok := response["incomplete_details"].(map[string]any); ok && details["reason"] == "max_output_tokens" && !excelUsagePresent(round.Usage) {
					fail(fmt.Errorf("Excel truncated response is missing valid usage"))
					return
				}
			}
		}
		if publication.started && round.Terminal != "response.completed" {
			excelMarkPartialFailure(response)
		}
		response["output"] = mapped
		if round.Terminal != "response.completed" {
			public := opts.publicExcelEnvelope(map[string]any{"type": round.Terminal, "response": response}, publishedTools)
			response, _ = public["response"].(map[string]any)
		}
		body.state.mu.Lock()
		body.state.terminal, body.state.response = round.Terminal, cloneExcelObject(response)
		body.state.gatewayFailure = false
		body.state.diagnosticBody = diagnosticBody
		if round.Terminal != "response.completed" {
			body.state.err = fmt.Errorf("Excel upstream ended with %s", round.Terminal)
		}
		body.state.mu.Unlock()
		if err = publishExcelBufferedResponse(response, mapped, round.Terminal, emit, publication); err != nil {
			body.confirmDelivery(false)
			body.state.mu.Lock()
			body.state.err = err
			body.state.mu.Unlock()
			_ = writer.CloseWithError(err)
			return
		}
		_ = writer.Close()
	}()
	// A canceled HTTP owner may be blocked in a pipe write instead of select.
	go func() {
		select {
		case <-ctx.Done():
			_ = writer.CloseWithError(ctx.Err())
			body.closeSource()
		case <-body.done:
		}
	}()
	return body
}

// Buffered compatibility converters expose reasoning through their summary
// view. Copy visible reasoning into that view without changing native snapshots
// or treating opaque encrypted content as visible text.
func excelBufferedVisibleReasoningResponse(response *apicompat.ResponsesResponse) *apicompat.ResponsesResponse {
	if response == nil {
		return nil
	}
	copy := *response
	copy.Output = append([]apicompat.ResponsesOutput(nil), response.Output...)
	for i := range copy.Output {
		item := &copy.Output[i]
		if item.Type != "reasoning" {
			continue
		}
		var visible []apicompat.ResponsesSummary
		for _, part := range item.Content {
			if part.Type == "reasoning_text" {
				visible = append(visible, apicompat.ResponsesSummary{Type: "summary_text", Text: part.Text})
			}
		}
		if len(visible) > 0 {
			item.Summary = append(visible, item.Summary...)
		}
	}
	return &copy
}

// Emit a single coherent lifecycle from final, validated snapshots. Each text
// is emitted once as a complete delta, not replayed from a rejected draft.
func publishExcelBufferedResponse(response map[string]any, output []any, terminal string, emit func(map[string]any) error, publications ...excelBufferedPublication) error {
	publication := excelBufferedPublication{}
	if len(publications) > 0 {
		publication = publications[0]
	}
	start := cloneExcelObject(response)
	start["status"], start["output"] = "in_progress", []any{}
	delete(start, "usage")
	delete(start, "error")
	delete(start, "incomplete_details")
	if !publication.started {
		for _, typ := range []string{"response.created", "response.in_progress"} {
			if err := emit(map[string]any{"type": typ, "response": cloneExcelObject(start)}); err != nil {
				return err
			}
		}
	}
	for index, raw := range output {
		outputIndex := index
		if len(publication.indices) > index {
			outputIndex = publication.indices[index]
		}
		item, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("invalid Excel buffered output item")
		}
		if publication.completed[outputIndex] != nil && (item["type"] == "function_call" || item["type"] == "custom_tool_call") {
			continue
		}
		if publication.previews != nil && publication.announced[outputIndex] && (item["type"] == "function_call" || item["type"] == "custom_tool_call") {
			if preview := publication.previews.at(outputIndex); preview != nil {
				if preview.done {
					continue
				}
				field, prefix := excelCallField(item)
				text, _ := item[field].(string)
				if !strings.HasPrefix(text, preview.text.String()) {
					return excelToolError("streamed_arguments_mismatch")
				}
				if suffix := text[preview.text.Len():]; suffix != "" {
					if err := emit(map[string]any{"type": prefix + ".delta", "output_index": outputIndex, "item_id": item["id"], "delta": suffix}); err != nil {
						return err
					}
				}
				if err := emit(map[string]any{"type": prefix + ".done", "output_index": outputIndex, "item_id": item["id"], field: text}); err != nil {
					return err
				}
				if err := emit(map[string]any{"type": "response.output_item.done", "output_index": outputIndex, "item": cloneExcelObject(item)}); err != nil {
					return err
				}
				preview.done = true
				continue
			}
		}
		added := cloneExcelObject(item)
		if _, exists := added["status"]; exists {
			added["status"] = "in_progress"
		}
		switch item["type"] {
		case "message":
			added["content"] = []any{}
		case "reasoning":
			if _, exists := added["content"]; exists {
				added["content"] = []any{}
			}
			if _, exists := added["summary"]; exists {
				added["summary"] = []any{}
			}
		case "function_call":
			added["arguments"] = ""
		case "custom_tool_call":
			added["input"] = ""
		}
		if err := emit(map[string]any{"type": "response.output_item.added", "output_index": outputIndex, "item": added}); err != nil {
			return err
		}
		if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
			field, prefix := excelCallField(item)
			text, _ := item[field].(string)
			if text != "" {
				if err := emit(map[string]any{"type": prefix + ".delta", "output_index": outputIndex, "item_id": item["id"], "delta": text}); err != nil {
					return err
				}
			}
			if err := emit(map[string]any{"type": prefix + ".done", "output_index": outputIndex, "item_id": item["id"], field: text}); err != nil {
				return err
			}
		}
		for _, field := range []string{"content", "summary"} {
			parts, _ := item[field].([]any)
			for partIndex, rawPart := range parts {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				prefix, valueField, indexField, partPrefix := "", "text", "content_index", "response.content_part"
				switch part["type"] {
				case "output_text":
					prefix = "response.output_text"
				case "refusal":
					prefix, valueField = "response.refusal", "refusal"
				case "reasoning_text":
					prefix = "response.reasoning_text"
				case "summary_text":
					prefix, indexField, partPrefix = "response.reasoning_summary_text", "summary_index", "response.reasoning_summary_part"
				default:
					continue
				}
				event := func(typ string) map[string]any {
					return map[string]any{"type": typ, "output_index": outputIndex, "item_id": item["id"], indexField: partIndex}
				}
				empty := cloneExcelObject(part)
				empty[valueField] = ""
				if prefix == "response.output_text" {
					empty["annotations"] = []any{}
				}
				addedPart := event(partPrefix + ".added")
				addedPart["part"] = empty
				if err := emit(addedPart); err != nil {
					return err
				}
				text, _ := part[valueField].(string)
				if text != "" {
					delta := event(prefix + ".delta")
					delta["delta"] = text
					if err := emit(delta); err != nil {
						return err
					}
				}
				if prefix == "response.output_text" {
					annotations, _ := part["annotations"].([]any)
					for ai, annotation := range annotations {
						annotationEvent := event("response.output_text.annotation.added")
						annotationEvent["annotation_index"], annotationEvent["annotation"] = ai, annotation
						if err := emit(annotationEvent); err != nil {
							return err
						}
					}
				}
				done := event(prefix + ".done")
				done[valueField] = text
				if err := emit(done); err != nil {
					return err
				}
				donePart := event(partPrefix + ".done")
				donePart["part"] = cloneExcelObject(part)
				if err := emit(donePart); err != nil {
					return err
				}
			}
		}
		if err := emit(map[string]any{"type": "response.output_item.done", "output_index": outputIndex, "item": cloneExcelObject(item)}); err != nil {
			return err
		}
	}
	return emit(map[string]any{"type": terminal, "response": response})
}
