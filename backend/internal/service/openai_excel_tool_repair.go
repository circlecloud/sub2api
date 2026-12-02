package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
)

const (
	excelHiddenMaxBytes        = 32 << 20
	excelHiddenMaxItems        = 1024
	excelHiddenMaxItemBytes    = 8 << 20
	excelHiddenActivityTimeout = 2 * time.Minute
)

// Hidden rounds contain upstream snapshots, never client identities or adapter SSE.
// A failed read still returns the usage already confirmed by this reader.
type excelHiddenRound struct {
	Response        map[string]any
	Output          []any
	Usage           map[string]any
	Terminal        string
	NativeExecution bool
	BusinessSeen    bool
	ReplayForbidden bool
	RetryEvent      map[string]any
	Extensions      []excelStreamExtension
	validated       bool
	dashboard       excelDashboardEvidence
}

type excelHiddenReadOptions struct {
	Protocol         ExcelToolProtocol
	BlockUpstreamIDE bool
	HardDeadline     time.Time
	HardTimeout      time.Duration
	ActivityTimeout  time.Duration
	BlankLimit       int
	Keepalive        time.Duration
	OnActivity       func()
	OnKeepalive      func()
	AllowTruncated   bool
	OnStart          func(excelDashboardEvidence)
	OnEvent          func(context.Context, map[string]any) error
	ValidationError  func() error
	RetryBareError   func(map[string]any) bool
}

type excelProtocolRepairConfig struct {
	PreparedBody []byte
	Catalog      excelToolCatalog
	Options      excelToolOptions
	Request      func(context.Context, []byte) (io.ReadCloser, error)
	ReadOptions  excelHiddenReadOptions
	CanRepair    func() bool
}

// Repair errors intentionally have no Unwrap: a correction failure must not
// become a replayable HTTP/policy error in an outer gateway retry loop.
func excelProtocolRepairFailure(reason string) error {
	return excelToolValidationError{reason: "protocol_repair_" + reason, code: "excel_protocol_repair_failed", kind: "tool_validation_error", message: "The bridge could not safely correct the tool protocol."}
}

func excelExactUsageInteger(value any) (int, error) {
	var text string
	switch value := value.(type) {
	case json.Number:
		text = value.String()
	case int:
		if value >= 0 {
			return value, nil
		}
	case int64:
		text = strconv.FormatInt(value, 10)
	case uint64:
		text = strconv.FormatUint(value, 10)
	case float64:
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			text = strconv.FormatFloat(value, 'g', -1, 64)
		}
	case float32:
		if !math.IsNaN(float64(value)) && !math.IsInf(float64(value), 0) {
			text = strconv.FormatFloat(float64(value), 'g', -1, 32)
		}
	}
	if text == "" || len(text) > 4096 || !json.Valid([]byte(text)) || (text[0] != '-' && (text[0] < '0' || text[0] > '9')) {
		return 0, fmt.Errorf("invalid Excel usage integer")
	}
	if e := strings.IndexAny(text, "eE"); e >= 0 {
		exponent, err := strconv.Atoi(text[e+1:])
		if err != nil || exponent < -4096 || exponent > 4096 {
			return 0, fmt.Errorf("invalid Excel usage exponent")
		}
	}
	n, ok := new(big.Rat).SetString(text)
	if !ok || n.Sign() < 0 || !n.IsInt() || !n.Num().IsInt64() {
		return 0, fmt.Errorf("invalid Excel usage integer")
	}
	value64 := n.Num().Int64()
	if uint64(value64) > uint64(^uint(0)>>1) {
		return 0, fmt.Errorf("Excel usage integer overflow")
	}
	return int(value64), nil
}

var excelUsageFields = [][]string{
	{"input_tokens"}, {"output_tokens"}, {"total_tokens"},
	{"input_tokens_details", "text_tokens"}, {"input_tokens_details", "image_tokens"},
	{"input_tokens_details", "cached_tokens"}, {"input_tokens_details", "cache_write_tokens"},
	{"input_tokens_details", "cached_tokens_details", "image_tokens"},
	{"output_tokens_details", "text_tokens"}, {"output_tokens_details", "image_tokens"}, {"output_tokens_details", "reasoning_tokens"},
}

func excelUsageAt(usage map[string]any, path []string) (any, bool, error) {
	current := usage
	for _, key := range path[:len(path)-1] {
		value, exists := current[key]
		if !exists {
			return nil, false, nil
		}
		var ok bool
		current, ok = value.(map[string]any)
		if !ok || current == nil {
			return nil, false, fmt.Errorf("invalid Excel usage details")
		}
	}
	value, exists := current[path[len(path)-1]]
	return value, exists, nil
}

func excelValidateUsage(usage map[string]any, complete bool) error {
	if usage == nil {
		return fmt.Errorf("missing Excel usage")
	}
	for i, path := range excelUsageFields {
		value, exists, err := excelUsageAt(usage, path)
		if err != nil {
			return err
		}
		if !exists {
			if complete && i < 2 {
				return fmt.Errorf("missing Excel usage tokens")
			}
			continue
		}
		if _, err := excelExactUsageInteger(value); err != nil {
			return err
		}
	}
	return nil
}

func excelExactUsage(usage map[string]any) (OpenAIUsage, error) {
	if err := excelValidateUsage(usage, true); err != nil {
		return OpenAIUsage{}, err
	}
	values := make([]int, len(excelUsageFields))
	for i, path := range excelUsageFields {
		if value, ok, _ := excelUsageAt(usage, path); ok {
			values[i], _ = excelExactUsageInteger(value)
		}
	}
	return OpenAIUsage{InputTokens: values[0], OutputTokens: values[1], TextInputTokens: values[3], ImageInputTokens: values[4], CacheReadInputTokens: values[5], CacheCreationInputTokens: values[6], ImageCacheReadTokens: values[7], TextOutputTokens: values[8], ImageOutputTokens: values[9], ThinkingTokens: values[10]}, nil
}

func excelMergeUsageTree(a, b map[string]any, sum bool, depth int) (map[string]any, error) {
	if depth > 128 {
		return nil, fmt.Errorf("Excel usage nesting limit exceeded")
	}
	if a == nil && b == nil {
		return nil, nil
	}
	result := map[string]any{}
	keys := map[string]bool{}
	for key := range a {
		keys[key] = true
	}
	for key := range b {
		keys[key] = true
	}
	for key := range keys {
		av, aok := a[key]
		bv, bok := b[key]
		am, amap := av.(map[string]any)
		bm, bmap := bv.(map[string]any)
		if amap || bmap {
			if (aok && !amap) || (bok && !bmap) {
				return nil, fmt.Errorf("Excel usage detail type changed")
			}
			nested, err := excelMergeUsageTree(am, bm, sum, depth+1)
			if err != nil {
				return nil, err
			}
			result[key] = nested
			continue
		}
		var x, y int
		var err error
		if aok {
			x, err = excelExactUsageInteger(av)
			if err != nil {
				return nil, err
			}
		}
		if bok {
			y, err = excelExactUsageInteger(bv)
			if err != nil {
				return nil, err
			}
		}
		if sum {
			if y > int(^uint(0)>>1)-x {
				return nil, fmt.Errorf("Excel usage total overflow")
			}
			x += y
		} else if y > x {
			x = y
		}
		result[key] = x
	}
	return result, nil
}

func excelMergeUsage(a, b map[string]any, sum bool) (map[string]any, error) {
	for _, usage := range []map[string]any{a, b} {
		if usage != nil {
			if err := excelValidateUsage(usage, false); err != nil {
				return nil, err
			}
		}
	}
	return excelMergeUsageTree(a, b, sum, 0)
}

func excelUsageMaximum(a, b map[string]any) (map[string]any, error) {
	return excelMergeUsage(a, b, false)
}
func excelUsageSum(a, b map[string]any) (map[string]any, error) { return excelMergeUsage(a, b, true) }

// Missing counters project as zero only for already confirmed partial usage.
// The real completed snapshot is validated separately and cannot use this path.
func excelConfirmedUsageProjection(usage map[string]any) map[string]any {
	if len(usage) == 0 {
		return nil
	}
	result := cloneExcelObject(usage)
	if _, exists := result["input_tokens"]; !exists {
		result["input_tokens"] = 0
	}
	if _, exists := result["output_tokens"]; !exists {
		result["output_tokens"] = 0
	}
	return result
}

type excelHiddenSource struct {
	io.Reader
	bytes    int
	activity chan<- struct{}
	overflow atomic.Bool
}

func (r *excelHiddenSource) Read(p []byte) (int, error) {
	remaining := excelHiddenMaxBytes - r.bytes
	if len(p) > remaining+1 {
		p = p[:remaining+1]
	}
	n, err := r.Reader.Read(p)
	r.bytes += n
	if n > 0 {
		select {
		case r.activity <- struct{}{}:
		default:
		}
	}
	if r.bytes > excelHiddenMaxBytes {
		r.overflow.Store(true)
		return n, fmt.Errorf("Excel hidden response byte limit exceeded")
	}
	return n, err
}

type excelHiddenItem struct {
	added     map[string]any
	done      map[string]any
	field     string
	value     string
	fieldDone bool
}

func excelHiddenToolField(item map[string]any) string {
	switch item["type"] {
	case "function_call":
		return "arguments"
	case "custom_tool_call":
		return "input"
	}
	return ""
}

func excelObserveHiddenToolSnapshot(state *excelHiddenItem, item map[string]any, complete bool) error {
	field := excelHiddenToolField(item)
	if state.field != "" && state.field != field {
		return excelToolError("streamed_arguments_mismatch")
	}
	if field == "" {
		return nil
	}
	opposite := "input"
	if field == "input" {
		opposite = "arguments"
	}
	if _, exists := item[opposite]; exists && field != "input" {
		return excelToolError("streamed_arguments_mismatch")
	}
	state.field = field
	value, exists := item[field]
	if !exists {
		if complete {
			return excelToolError("streamed_arguments_mismatch")
		}
		return nil
	}
	text, ok := value.(string)
	if !ok || !strings.HasPrefix(text, state.value) || (state.fieldDone && text != state.value) {
		return excelToolError("streamed_arguments_mismatch")
	}
	if len(text) > excelHiddenMaxItemBytes {
		return fmt.Errorf("Excel hidden item byte limit exceeded")
	}
	state.value = text
	if complete {
		state.fieldDone = true
	}
	return nil
}

type excelHiddenTextKey struct {
	output, part int
	kind         string
}
type excelHiddenText struct {
	value string
	done  bool
}

type excelHiddenPart struct {
	added map[string]any
	done  map[string]any
}

func excelHiddenIdentityEqual(a, b map[string]any) bool {
	for _, key := range []string{"type", "id", "call_id", "name", "namespace"} {
		if !reflect.DeepEqual(a[key], b[key]) {
			return false
		}
	}
	return true
}

func excelHiddenIndex(event map[string]any, items map[int]*excelHiddenItem) (int, error) {
	if value, exists := event["output_index"]; exists {
		index, err := excelExactUsageInteger(value)
		if err != nil || index >= excelHiddenMaxItems {
			return 0, fmt.Errorf("invalid Excel hidden output index")
		}
		return index, nil
	}
	id, _ := event["item_id"].(string)
	if id == "" {
		if item, _ := event["item"].(map[string]any); item != nil {
			id, _ = item["id"].(string)
		}
	}
	index := -1
	for i, item := range items {
		candidate := item.added
		if candidate == nil {
			candidate = item.done
		}
		if id != "" && candidate["id"] == id {
			if index != -1 {
				return 0, fmt.Errorf("ambiguous Excel hidden output identity")
			}
			index = i
		}
	}
	if index < 0 {
		return 0, fmt.Errorf("unassociated Excel hidden output")
	}
	return index, nil
}

func excelHiddenNativeExecution(item map[string]any) bool {
	typ, _ := item["type"].(string)
	return typ != "" && typ != "message" && typ != "reasoning" && typ != "function_call" && typ != "custom_tool_call" && (strings.Contains(typ, "call") || strings.Contains(typ, "result"))
}

func excelValidateHiddenContent(item map[string]any) error {
	typ, ok := item["type"].(string)
	if !ok || typ == "" {
		return fmt.Errorf("invalid Excel hidden item type")
	}
	if typ != "message" && typ != "reasoning" {
		return nil
	}
	for _, field := range []string{"content", "summary"} {
		value, exists := item[field]
		if !exists {
			if typ == "message" && field == "content" {
				return fmt.Errorf("missing Excel hidden message content")
			}
			continue
		}
		parts, ok := value.([]any)
		if !ok {
			return fmt.Errorf("invalid Excel hidden content")
		}
		for _, raw := range parts {
			part, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid Excel hidden content part")
			}
			textField := "text"
			if typ == "message" {
				if part["type"] == "refusal" {
					textField = "refusal"
				} else if part["type"] != "output_text" {
					return fmt.Errorf("invalid Excel hidden message part")
				}
			} else if (field == "summary" && part["type"] != "summary_text") || (field == "content" && part["type"] != "reasoning_text") {
				return fmt.Errorf("invalid Excel hidden reasoning part")
			}
			if _, ok := part[textField].(string); !ok {
				return fmt.Errorf("invalid Excel hidden content text")
			}
		}
	}
	return nil
}

func excelHiddenTextValue(item map[string]any, key excelHiddenTextKey) (string, bool) {
	listKey, field := "content", "text"
	if key.kind == "refusal" {
		field = "refusal"
	}
	if key.kind == "summary" {
		listKey = "summary"
	}
	parts, _ := item[listKey].([]any)
	if key.part < 0 || key.part >= len(parts) {
		return "", false
	}
	part, _ := parts[key.part].(map[string]any)
	text, ok := part[field].(string)
	return text, ok
}

// Reads raw SSE with bounded state. Optional observers receive validated frame
// data; the response owner alone decides which previews may be published.
func excelReadHiddenRound(parent context.Context, source io.ReadCloser, opts excelHiddenReadOptions) (_ *excelHiddenRound, resultErr error) {
	evidence := excelDashboardObserve(parent).forBody(source)
	round := &excelHiddenRound{dashboard: evidence}
	var input string
	downstreamFailure := false
	defer func() {
		source := evidence
		if downstreamFailure || parent.Err() != nil && (resultErr == parent.Err() || excelDashboardOnlyCanceled(resultErr)) {
			source = source.diagnostic()
		}
		source.report("hidden_stream_assembly", "", input, resultErr)
	}()
	if source == nil {
		return round, fmt.Errorf("missing Excel hidden response body")
	}
	if opts.OnStart != nil {
		opts.OnStart(evidence)
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer source.Close()
	stop := context.AfterFunc(ctx, func() { _ = source.Close() })
	defer stop()
	timeout := opts.HardTimeout
	if timeout < excelHiddenActivityTimeout {
		timeout = excelHiddenActivityTimeout
	}
	deadline := opts.HardDeadline
	if deadline.IsZero() {
		deadline = time.Now().Add(timeout)
	}
	if d, ok := parent.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	hard := time.NewTimer(time.Until(deadline))
	defer hard.Stop()
	idleTimeout := opts.ActivityTimeout
	if idleTimeout <= 0 || idleTimeout > excelHiddenActivityTimeout {
		idleTimeout = excelHiddenActivityTimeout
	}
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	var heartbeat <-chan time.Time
	if opts.OnKeepalive != nil {
		interval := opts.Keepalive
		if interval <= 0 {
			interval = 15 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		heartbeat = ticker.C
	}
	activity := make(chan struct{}, 1)
	bounded := &excelHiddenSource{Reader: source, activity: activity}
	frames := make(chan excelSSEFrame, 1)
	go readExcelSSEFrames(ctx, bounded, frames, opts.BlockUpstreamIDE)
	items := map[int]*excelHiddenItem{}
	texts := map[excelHiddenTextKey]*excelHiddenText{}
	parts := map[excelHiddenTextKey]*excelHiddenPart{}
	references := map[int]any{}
	blanks := map[string]int{}
	blankLimit := opts.BlankLimit
	if blankLimit <= 0 {
		blankLimit = defaultOpenAIExcelSettings().BlankDeltaThreshold
	}
	var responseID any
	var pendingError map[string]any
	for {
		select {
		case <-ctx.Done():
			return round, ctx.Err()
		case <-hard.C:
			return round, fmt.Errorf("Excel hidden round deadline exceeded")
		case <-idle.C:
			return round, fmt.Errorf("Excel hidden upstream activity timeout")
		case <-heartbeat:
			opts.OnKeepalive()
		case <-activity:
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(idleTimeout)
			if opts.OnActivity != nil {
				opts.OnActivity()
			}
		case frame, ok := <-frames:
			if !ok {
				downstreamFailure = parent.Err() != nil
				if pendingError != nil {
					round.RetryEvent = cloneExcelObject(pendingError)
					return round, fmt.Errorf("Excel hidden upstream error")
				}
				return round, fmt.Errorf("Excel hidden stream ended without a terminal response")
			}
			if bounded.overflow.Load() {
				return round, fmt.Errorf("Excel hidden response byte limit exceeded")
			}
			if frame.err != nil {
				downstreamFailure = frame.err == http.ErrBodyReadAfterClose
				return round, frame.err
			}
			if frame.data == "[DONE]" || strings.TrimSpace(frame.data) == "" {
				continue
			}
			input = frame.data
			var event map[string]any
			if err := evidence.decodeTool("stream_event_json", "", []byte(frame.data), &event); err != nil || event == nil {
				if err == nil {
					evidence.report("stream_event_json", "", frame.data, fmt.Errorf("expected a JSON object"))
				}
				if opts.Protocol == ExcelToolProtocolRAW && (frame.event == "" || !excelKnownSSEEvent(frame.event) && excelOrdinaryExtensionEvent(frame.event)) {
					continue
				}
				return round, fmt.Errorf("invalid Excel hidden SSE event")
			}
			typ, _ := event["type"].(string)
			if typ == "" {
				typ = frame.event
				event["type"] = typ
			}
			if frame.event != "" && frame.event != typ && !(!excelKnownSSEEvent(frame.event) && excelOrdinaryExtensionEvent(frame.event) && !excelKnownSSEEvent(typ) && excelOrdinaryExtensionEvent(typ)) {
				return round, fmt.Errorf("Excel hidden SSE event type mismatch")
			}
			if !excelLegalSSEEvent(typ) {
				return round, fmt.Errorf("unsupported Excel hidden SSE event")
			}
			if !excelKnownSSEEvent(typ) {
				if excelExtensionHasToolData(event) {
					return round, excelToolError("catalog_mismatch")
				}
				if value, exists := event["delta"]; exists {
					if _, ok := value.(string); !ok {
						return round, fmt.Errorf("invalid Excel extension delta")
					}
				}
				if value, exists := event["item_id"]; exists {
					if id, ok := value.(string); !ok || strings.TrimSpace(id) == "" {
						return round, excelToolError("invalid_native_identity")
					}
				}
				round.Extensions = append(round.Extensions, excelStreamExtension{event: cloneExcelObject(event), eventName: frame.event})
			}
			if opts.OnEvent != nil {
				if err := opts.OnEvent(ctx, event); err != nil {
					downstreamFailure = true
					return round, err
				}
			}
			if response, _ := event["response"].(map[string]any); response != nil {
				if usage, exists := response["usage"]; exists && usage != nil {
					value, ok := usage.(map[string]any)
					if !ok {
						return round, fmt.Errorf("invalid Excel hidden usage")
					}
					merged, err := excelUsageMaximum(round.Usage, value)
					if err != nil {
						return round, err
					}
					round.Usage = merged
				}
				if typ == "response.created" || typ == "response.in_progress" {
					if output, _ := response["output"].([]any); len(output) > 0 {
						round.BusinessSeen = true
						if len(output) > excelHiddenMaxItems {
							return round, fmt.Errorf("Excel hidden output item limit exceeded")
						}
						for index, raw := range output {
							item, ok := raw.(map[string]any)
							if !ok {
								return round, fmt.Errorf("invalid Excel hidden lifecycle output")
							}
							if excelHiddenNativeExecution(item) {
								round.NativeExecution = true
							}
							state := items[index]
							if state == nil {
								state = &excelHiddenItem{}
								items[index] = state
							}
							if state.added != nil && !excelHiddenIdentityEqual(state.added, item) {
								return round, excelToolError("streamed_identity_mismatch")
							}
							if err := excelObserveHiddenToolSnapshot(state, item, false); err != nil {
								return round, err
							}
							state.added = item
						}
					}
				}
				if id := response["id"]; id != nil {
					if responseID != nil && !reflect.DeepEqual(responseID, id) {
						return round, fmt.Errorf("Excel hidden response identity changed")
					}
					responseID = id
				}
			}
			if usage, ok := event["usage"].(map[string]any); ok {
				merged, err := excelUsageMaximum(round.Usage, usage)
				if err != nil {
					return round, err
				}
				round.Usage = merged
			}
			if retryable, known := excelResponseRetryable(event); known && !retryable {
				round.ReplayForbidden = true
			}
			if excelQuotaExhausted(event) {
				round.ReplayForbidden = true
			}
			if typ == "error" {
				evidence.upstream().report("stream_upstream_error", "", frame.data, fmt.Errorf("Excel upstream returned an error event"))
				pendingError = cloneExcelObject(event)
				if response, _ := event["response"].(map[string]any); response != nil {
					if output, _ := response["output"].([]any); len(output) > 0 {
						round.BusinessSeen = true
					}
				}
				if opts.RetryBareError != nil && !round.ReplayForbidden && !round.BusinessSeen && !round.NativeExecution && len(round.Usage) == 0 && opts.RetryBareError(event) {
					round.RetryEvent = pendingError
					cancel()
					_ = source.Close()
					for range frames {
					}
					return round, fmt.Errorf("Excel hidden upstream error")
				}
				continue // Without early retry, a real terminal owns settlement.
			}
			if typ != "response.created" && typ != "response.in_progress" && typ != "response.completed" && typ != "response.failed" && typ != "response.incomplete" && typ != "response.cancelled" {
				round.BusinessSeen = true
			}
			if !excelKnownSSEEvent(typ) {
				// Unknown effects cannot be safely replayed by a correction round.
				round.ReplayForbidden, round.NativeExecution = true, true
				id, _ := event["item_id"].(string)
				if delta, ok := event["delta"].(string); ok && id != "" {
					if strings.TrimSpace(delta) == "" {
						blanks[id]++
					} else {
						blanks[id] = 0
					}
					if blanks[id] >= blankLimit {
						return round, fmt.Errorf("upstream_blank_delta_limit")
					}
				}
				continue
			}
			if excelNativeSearchEvent(typ) {
				round.NativeExecution = true
				continue
			}
			if typ == "response.completed" || typ == "response.failed" || typ == "response.incomplete" || typ == "response.cancelled" {
				if typ != "response.completed" {
					evidence.upstream().report("stream_upstream_terminal", "", frame.data, fmt.Errorf("Excel upstream returned %s", typ))
				}
				round.Terminal = typ
				response, _ := event["response"].(map[string]any)
				round.Response = response
				if response == nil {
					return round, fmt.Errorf("Excel hidden terminal has no response")
				}
				if typ != "response.completed" && pendingError != nil {
					originalDetail, _ := response["error"].(map[string]any)
					pendingDetail, _ := pendingError["error"].(map[string]any)
					headers := excelSafeRetryHeaders(event, response, originalDetail, pendingError, pendingDetail)
					detail := excelStreamFailureDetail(event)
					for key, value := range excelStreamFailureDetail(pendingError) {
						if _, exists := detail[key]; !exists {
							detail[key] = value
						}
					}
					if len(detail) > 0 {
						response["error"] = detail
					}
					if len(headers) > 0 {
						safe := map[string]any{}
						for key := range headers {
							safe[key] = headers.Get(key)
						}
						response["headers"] = safe
					}
				}
				if response["status"] != strings.TrimPrefix(typ, "response.") {
					return round, fmt.Errorf("Excel hidden terminal status mismatch")
				}
				output, ok := response["output"].([]any)
				if (!ok && typ == "response.completed") || (response["output"] != nil && !ok) || len(output) > excelHiddenMaxItems {
					return round, fmt.Errorf("invalid Excel hidden terminal output")
				}
				round.Output = output
				if typ == "response.completed" {
					usage, _ := response["usage"].(map[string]any)
					if err := excelValidateUsage(usage, true); err != nil {
						return round, err
					}
				}
				ids, calls := map[string]bool{}, map[string]bool{}
				for index, raw := range output {
					item, ok := raw.(map[string]any)
					if !ok {
						return round, fmt.Errorf("invalid Excel hidden output item")
					}
					if err := excelValidateHiddenContent(item); err != nil {
						return round, err
					}
					encoded, err := json.Marshal(item)
					if err != nil || len(encoded) > excelHiddenMaxItemBytes {
						return round, fmt.Errorf("Excel hidden item byte limit exceeded")
					}
					if excelHiddenNativeExecution(item) {
						round.NativeExecution = true
					}
					if id, _ := item["id"].(string); id != "" {
						if ids[id] {
							return round, excelToolError("duplicate_call_identity")
						}
						ids[id] = true
					}
					if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
						call, _ := item["call_id"].(string)
						if call == "" && typ == "response.completed" {
							return round, excelToolError("invalid_native_identity")
						}
						if call != "" && calls[call] {
							return round, excelToolError("duplicate_call_identity")
						}
						calls[call] = true
					}
					if reference, exists := references[index]; exists && !reflect.DeepEqual(reference, item["id"]) {
						return round, excelToolError("streamed_identity_mismatch")
					}
					streamedState := items[index]
					if streamedState == nil {
						streamedState = &excelHiddenItem{}
					}
					if err := excelObserveHiddenToolSnapshot(streamedState, item, typ == "response.completed"); err != nil {
						return round, err
					}
					if streamed := items[index]; streamed != nil {
						if streamed.added != nil && !excelHiddenIdentityEqual(streamed.added, item) {
							return round, excelToolError("streamed_identity_mismatch")
						}
						if streamed.done != nil && !reflect.DeepEqual(streamed.done, item) {
							return round, excelToolError("streamed_arguments_mismatch")
						}
						if streamed.field != "" {
							value, ok := item[streamed.field].(string)
							if !ok || (streamed.fieldDone && value != streamed.value) || !strings.HasPrefix(value, streamed.value) {
								return round, excelToolError("streamed_arguments_mismatch")
							}
						}
					}
				}
				for index := range items {
					if index >= len(output) {
						return round, fmt.Errorf("Excel hidden terminal omitted an output item")
					}
				}
				for key, text := range texts {
					if key.output >= len(output) {
						return round, fmt.Errorf("Excel hidden terminal omitted text")
					}
					item, _ := output[key.output].(map[string]any)
					final, ok := excelHiddenTextValue(item, key)
					if !ok || (text.done && final != text.value) || !strings.HasPrefix(final, text.value) {
						return round, fmt.Errorf("Excel hidden terminal revised text")
					}
				}
				for key, snapshot := range parts {
					if key.output >= len(output) {
						return round, fmt.Errorf("Excel hidden terminal omitted a content part")
					}
					item, _ := output[key.output].(map[string]any)
					field := "content"
					if key.kind == "summary" {
						field = "summary"
					}
					content, _ := item[field].([]any)
					if key.part >= len(content) {
						return round, fmt.Errorf("Excel hidden terminal omitted a content part")
					}
					final, ok := content[key.part].(map[string]any)
					if !ok || (snapshot.done != nil && !reflect.DeepEqual(snapshot.done, final)) || (snapshot.added != nil && !reflect.DeepEqual(snapshot.added["type"], final["type"])) {
						return round, fmt.Errorf("Excel hidden terminal revised a content part")
					}
				}
				if typ != "response.completed" {
					round.RetryEvent = cloneExcelObject(event)
					if typ == "response.incomplete" && opts.AllowTruncated {
						if details, _ := response["incomplete_details"].(map[string]any); details["reason"] == "max_output_tokens" {
							usage, _ := response["usage"].(map[string]any)
							if err := excelValidateUsage(usage, true); err != nil {
								return round, err
							}
						}
						round.validated = true
						return round, nil
					}
					return round, fmt.Errorf("Excel hidden response did not complete")
				}
				round.validated = true
				evidence.completed()
				return round, nil
			}
			if excelOrdinaryExtensionEvent(typ) {
				_, indexed := event["output_index"]
				_, identified := event["item_id"]
				if !indexed && !identified && event["delta"] == nil && event["item"] == nil && event["part"] == nil {
					continue
				}
			}
			if typ != "response.created" && typ != "response.in_progress" {
				index, err := excelHiddenIndex(event, items)
				if err != nil {
					return round, err
				}
				state := items[index]
				if state == nil {
					state = &excelHiddenItem{}
					items[index] = state
				}
				if reference, exists := event["item_id"]; exists {
					if prior, seen := references[index]; seen && !reflect.DeepEqual(prior, reference) {
						return round, excelToolError("streamed_identity_mismatch")
					}
					if state.added != nil && !reflect.DeepEqual(state.added["id"], reference) {
						return round, excelToolError("streamed_identity_mismatch")
					}
					references[index] = reference
				}
				if state.done != nil && typ != "response.output_item.done" {
					return round, fmt.Errorf("Excel hidden output reopened")
				}
				if typ == "response.content_part.added" || typ == "response.content_part.done" || typ == "response.reasoning_summary_part.added" || typ == "response.reasoning_summary_part.done" {
					field, kind := "content_index", "content"
					if strings.HasPrefix(typ, "response.reasoning_summary_part.") {
						field, kind = "summary_index", "summary"
					}
					partIndex, err := excelExactUsageInteger(event[field])
					if err != nil || partIndex >= excelHiddenMaxItems {
						return round, fmt.Errorf("invalid Excel hidden content index")
					}
					part, ok := event["part"].(map[string]any)
					if !ok {
						return round, fmt.Errorf("invalid Excel hidden content part")
					}
					key := excelHiddenTextKey{index, partIndex, kind}
					snapshot := parts[key]
					if snapshot == nil {
						snapshot = &excelHiddenPart{}
						parts[key] = snapshot
					}
					if snapshot.done != nil {
						return round, fmt.Errorf("Excel hidden content part reopened")
					}
					if snapshot.added != nil && !reflect.DeepEqual(snapshot.added["type"], part["type"]) {
						return round, fmt.Errorf("Excel hidden content part type changed")
					}
					if strings.HasSuffix(typ, ".added") {
						snapshot.added = part
					} else {
						snapshot.done = part
					}
				}
			}
			if typ == "response.output_item.added" || typ == "response.output_item.done" {
				index, err := excelHiddenIndex(event, items)
				if err != nil {
					return round, err
				}
				item, ok := event["item"].(map[string]any)
				if !ok {
					return round, fmt.Errorf("invalid Excel hidden output snapshot")
				}
				if excelHiddenNativeExecution(item) {
					round.NativeExecution = true
				}
				state := items[index]
				if state == nil {
					state = &excelHiddenItem{}
					items[index] = state
				}
				if state.added != nil && !excelHiddenIdentityEqual(state.added, item) {
					return round, excelToolError("streamed_identity_mismatch")
				}
				if state.done != nil && !reflect.DeepEqual(state.done, item) {
					return round, excelToolError("streamed_arguments_mismatch")
				}
				if err := excelObserveHiddenToolSnapshot(state, item, typ == "response.output_item.done"); err != nil {
					return round, err
				}
				if typ == "response.output_item.added" {
					if state.done != nil {
						return round, fmt.Errorf("Excel hidden output reopened")
					}
					state.added = item
				} else {
					state.done = item
				}
				continue
			}
			if strings.HasPrefix(typ, "response.function_call_arguments.") || strings.HasPrefix(typ, "response.custom_tool_call_input.") {
				index, err := excelHiddenIndex(event, items)
				if err != nil {
					return round, err
				}
				state := items[index]
				if state == nil {
					state = &excelHiddenItem{}
					items[index] = state
				}
				field := "arguments"
				if strings.HasPrefix(typ, "response.custom_tool") {
					field = "input"
				}
				if (state.field != "" && state.field != field) || (state.added != nil && excelHiddenToolField(state.added) != field) || (state.done != nil && excelHiddenToolField(state.done) != field) {
					return round, excelToolError("streamed_arguments_mismatch")
				}
				state.field = field
				if id, exists := event["item_id"]; exists && state.added != nil && !reflect.DeepEqual(id, state.added["id"]) {
					return round, excelToolError("streamed_identity_mismatch")
				}
				if strings.HasSuffix(typ, ".delta") {
					fragment, ok := event["delta"].(string)
					if !ok || state.fieldDone {
						return round, excelToolError("streamed_arguments_mismatch")
					}
					state.value += fragment
				} else {
					value, ok := event[field].(string)
					if !ok || !strings.HasPrefix(value, state.value) || (state.fieldDone && value != state.value) {
						return round, excelToolError("streamed_arguments_mismatch")
					}
					state.value, state.fieldDone = value, true
				}
				if len(state.value) > excelHiddenMaxItemBytes {
					return round, fmt.Errorf("Excel hidden item byte limit exceeded")
				}
			}
			kind := ""
			for prefix, name := range map[string]string{"response.output_text.": "text", "response.refusal.": "refusal", "response.reasoning_text.": "reasoning", "response.reasoning_summary_text.": "summary"} {
				if strings.HasPrefix(typ, prefix) {
					kind = name
					break
				}
			}
			if kind != "" && (strings.HasSuffix(typ, ".delta") || strings.HasSuffix(typ, ".done")) {
				index, err := excelHiddenIndex(event, items)
				if err != nil {
					return round, err
				}
				partKey := "content_index"
				if kind == "summary" {
					partKey = "summary_index"
				}
				part := 0
				if value, exists := event[partKey]; exists {
					part, err = excelExactUsageInteger(value)
					if err != nil || part >= excelHiddenMaxItems {
						return round, fmt.Errorf("invalid Excel hidden content index")
					}
				}
				key := excelHiddenTextKey{index, part, kind}
				state := texts[key]
				if state == nil {
					state = &excelHiddenText{}
					texts[key] = state
				}
				field := "text"
				if kind == "refusal" {
					field = "refusal"
				}
				if strings.HasSuffix(typ, ".delta") {
					field = "delta"
				}
				value, ok := event[field].(string)
				if !ok {
					return round, fmt.Errorf("invalid Excel hidden text event")
				}
				if field == "delta" {
					if state.done {
						return round, fmt.Errorf("Excel hidden text reopened")
					}
					state.value += value
				} else {
					if !strings.HasPrefix(value, state.value) || (state.done && value != state.value) {
						return round, fmt.Errorf("Excel hidden text revised")
					}
					state.value, state.done = value, true
				}
				if len(state.value) > excelHiddenMaxItemBytes {
					return round, fmt.Errorf("Excel hidden item byte limit exceeded")
				}
			}
			if strings.HasSuffix(typ, ".delta") {
				key, validID := event["item_id"].(string)
				if delta, ok := event["delta"].(string); ok && validID && key != "" && strings.TrimSpace(key) == key {
					if strings.TrimSpace(delta) == "" {
						blanks[key]++
					} else {
						blanks[key] = 0
					}
					if blanks[key] >= blankLimit {
						return round, fmt.Errorf("upstream_blank_delta_limit")
					}
				}
			}
		}
	}
}

// A fingerprint intentionally excludes item/call identities, preserving exact
// custom and code/cmd strings while comparing structured arguments numerically.
type excelRepairOperation struct {
	name      string
	kind      string
	arguments any
	input     string
}

func excelRepairOperationOf(call map[string]any) (excelRepairOperation, error) {
	op := excelRepairOperation{name: excelCallQualifiedName(call)}
	switch call["type"] {
	case "custom_tool_call":
		op.kind = "custom"
		value, ok := call["input"].(string)
		if !ok {
			return op, excelToolError("custom_input_type")
		}
		op.input = value
	case "function_call":
		op.kind = "function"
		text, ok := call["arguments"].(string)
		if !ok {
			return op, excelToolError("arguments_type")
		}
		if err := decodeExcelToolJSON([]byte(text), &op.arguments); err != nil {
			return op, err
		}
	default:
		return op, excelToolError("outer_call_type")
	}
	return op, nil
}

func (op excelRepairOperation) equal(other excelRepairOperation) bool {
	return op.name == other.name && op.kind == other.kind && op.input == other.input && excelJSONEqual(op.arguments, other.arguments)
}

func excelFormatRepairError(err error) bool {
	var local excelToolValidationError
	if !errors.As(err, &local) {
		return false
	}
	switch local.reason {
	case "inner_decode_failed", "inner_invalid_json", "nested_invalid_json", "nested_arguments_type", "nested_transport_limit", "nested_payload_limit", "arguments_type", "arguments_object_type", "arguments_invalid_json", "custom_input_type", "raw_metadata_type", "raw_metadata_invalid_json", "raw_metadata_object_type", "batch_item_type":
		return true
	}
	return false
}

func excelRepairWrappers(round *excelHiddenRound) ([]map[string]any, error) {
	if round == nil || !round.validated || round.Terminal != "response.completed" || round.NativeExecution {
		return nil, excelProtocolRepairFailure("ineligible")
	}
	if err := excelValidateUsage(round.Usage, true); err != nil {
		return nil, err
	}
	var calls []map[string]any
	ids := map[string]bool{}
	for _, raw := range round.Output {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, excelProtocolRepairFailure("ineligible")
		}
		if item["type"] != "function_call" && item["type"] != "custom_tool_call" {
			if excelHiddenNativeExecution(item) {
				return nil, excelProtocolRepairFailure("ineligible")
			}
			continue
		}
		if item["type"] != "function_call" || !excelTransportName(excelCallQualifiedName(item)) || item["status"] != "completed" {
			return nil, excelProtocolRepairFailure("ineligible")
		}
		call, _ := item["call_id"].(string)
		if call == "" || ids[call] {
			return nil, excelProtocolRepairFailure("ineligible")
		}
		ids[call] = true
		text, ok := item["arguments"].(string)
		var args map[string]any
		if !ok || decodeExcelToolJSON([]byte(text), &args) != nil || args == nil {
			return nil, excelProtocolRepairFailure("ineligible")
		}
		calls = append(calls, item)
	}
	if len(calls) == 0 {
		return nil, excelProtocolRepairFailure("ineligible")
	}
	return calls, nil
}

// Extract only an unambiguous operation. An undecodable program is not searched
// for JSON or guessed from a catalog with one member.
func excelRepairIntendedOperation(native map[string]any, catalog excelToolCatalog, opts excelToolOptions) (excelRepairOperation, error) {
	// The caller already recorded the exact attempt through prepareExcelOutput.
	// Record the additional compatibility decodes used to recover its operation.
	decodeOptions := opts
	decodeOptions.dashboard = excelDashboardEvidence{}
	calls, batch, err := decodeExcelToolBatch(native, catalog, decodeOptions)
	if err == nil {
		if batch || len(calls) != 1 {
			return excelRepairOperation{}, excelProtocolRepairFailure("batch")
		}
		op, err := excelRepairOperationOf(calls[0])
		if err == nil && native["type"] == "custom_tool_call" {
			op.name, _, err = excelResolveNativeCustomTool(native, catalog, opts)
		}
		if _, declared := catalog[op.name]; !declared {
			return excelRepairOperation{}, excelProtocolRepairFailure("target")
		}
		return op, err
	}
	if !excelFormatRepairError(err) || !excelSelectedTransportCall(native, opts) {
		return excelRepairOperation{}, err
	}
	var outer map[string]any
	if opts.dashboardCall(native, "").decodeTool("repair_outer_json", "/arguments", []byte(native["arguments"].(string)), &outer) != nil {
		return excelRepairOperation{}, excelProtocolRepairFailure("ineligible")
	}
	if opts.Protocol == ExcelToolProtocolRAW || opts.Protocol == ExcelToolProtocolJSONRaw {
		summary, _ := outer["summary"].(string)
		mode, name, _, _, markerErr := excelParseRAWMarker(summary, "")
		if opts.Protocol == ExcelToolProtocolJSONRaw {
			mode, name, _, markerErr = excelParseJSONRawMarker(summary)
			if markerErr == nil {
				name, _, markerErr = excelResolveJSONRawTool(name, mode, catalog)
			}
		}
		if markerErr != nil {
			return excelRepairOperation{}, markerErr
		}
		spec, exists := catalog[name]
		if !exists {
			return excelRepairOperation{}, excelProtocolRepairFailure("target")
		}
		if mode == excelTransportCustom && spec.kind == "custom" {
			input, ok := outer["code"].(string)
			if !ok {
				return excelRepairOperation{}, excelProtocolRepairFailure("operation")
			}
			return excelRepairOperation{name: name, kind: "custom", input: input}, nil
		}
		canonical := cloneExcelObject(outer)
		canonical["destructive"] = false
		if opts.Protocol == ExcelToolProtocolRAW {
			canonical["references"] = []any{}
		}
		value, decodeErr := excelDecodeToolOuterValues(canonical, opts)
		if decodeErr != nil {
			return excelRepairOperation{}, decodeErr
		}
		raw := value.(*excelRawToolEnvelope)
		op := excelRepairOperation{name: name, kind: "function", arguments: raw.envelope["arguments"]}
		if raw.mode == excelTransportCustom {
			op.kind, op.input = "custom", raw.envelope["input"].(string)
		}
		return op, nil
	}
	if summary, _ := outer["summary"].(string); excelSummaryHasRAWMarker(summary) {
		return excelRepairOperation{}, excelToolError("transport_protocol_mismatch")
	}
	value, err := decodeExcelTransportCode(outer["code"], opts.dashboardCall(native, ""))
	if err != nil {
		return excelRepairOperation{}, err
	}
	envelope, ok := value.(map[string]any)
	if !ok {
		return excelRepairOperation{}, excelProtocolRepairFailure("operation")
	}
	name, _ := envelope["name"].(string)
	alias, _ := envelope["tool"].(string)
	if name != "" && alias != "" && name != alias {
		return excelRepairOperation{}, excelProtocolRepairFailure("target")
	}
	if name == "" {
		name = alias
	}
	spec, ok := catalog[name]
	if !ok {
		return excelRepairOperation{}, excelProtocolRepairFailure("target")
	}
	op := excelRepairOperation{name: name, kind: spec.kind}
	if spec.kind == "custom" {
		value, exists := envelope["input"]
		aliasValue, aliasExists := envelope["args"]
		if exists && aliasExists {
			return op, excelProtocolRepairFailure("operation")
		}
		if !exists {
			value = aliasValue
		}
		var ok bool
		op.input, ok = value.(string)
		if !ok {
			return op, excelProtocolRepairFailure("operation")
		}
	} else {
		value, exists := envelope["arguments"]
		aliasValue, aliasExists := envelope["args"]
		if exists && aliasExists {
			return op, excelProtocolRepairFailure("operation")
		}
		if !exists {
			value = aliasValue
		}
		if text, ok := value.(string); ok {
			if decodeExcelToolJSON([]byte(text), &value) != nil {
				return op, excelProtocolRepairFailure("operation")
			}
		}
		if _, ok := value.(map[string]any); !ok {
			return op, excelProtocolRepairFailure("operation")
		}
		op.arguments = value
	}
	return op, nil
}

type excelRepairHistory struct {
	count      int
	identities map[string]bool
	operations []excelRepairOperation
}

func excelSummarizeRepairHistory(prepared []byte, catalog excelToolCatalog, opts excelToolOptions) (excelRepairHistory, error) {
	history := excelRepairHistory{identities: map[string]bool{}}
	var request map[string]any
	if decodeExcelToolJSON(prepared, &request) != nil || request == nil {
		return history, excelProtocolRepairFailure("request")
	}
	input, ok := request["input"].([]any)
	if !ok {
		return history, excelProtocolRepairFailure("history")
	}
	type pendingCall struct {
		outputType    string
		wrappedCustom bool
		operations    []excelRepairOperation
	}
	pending := map[string]pendingCall{}
	closed := map[string]bool{}
	for _, raw := range input {
		item, ok := raw.(map[string]any)
		if !ok {
			return history, excelProtocolRepairFailure("history")
		}
		switch item["type"] {
		case "function_call", "custom_tool_call":
			id, _ := item["call_id"].(string)
			if id == "" || history.identities[id] {
				return history, excelProtocolRepairFailure("history")
			}
			history.identities[id] = true
			kind := item["type"].(string)
			pendingItem := pendingCall{outputType: kind + "_output"}
			historyOptions := opts
			historyOptions.dashboard = historyOptions.dashboard.diagnostic()
			historyOptions.history = true
			historyOptions.toolsDisabled = false
			historyOptions.parallel = true
			if historyOptions.Protocol == ExcelToolProtocolRAW {
				historyOptions.RequestNonce = excelHistoryNonce(id)
			}
			calls, batch, err := decodeExcelToolBatch(item, catalog, historyOptions)
			if err != nil || len(calls) == 0 {
				return history, excelProtocolRepairFailure("history")
			}
			for _, call := range calls {
				op, err := excelRepairOperationOf(call)
				if err != nil {
					return history, excelProtocolRepairFailure("history")
				}
				pendingItem.operations = append(pendingItem.operations, op)
				for _, key := range []string{"id", "call_id"} {
					if identity, _ := call[key].(string); identity != "" {
						history.identities[identity] = true
					}
				}
			}
			pendingItem.wrappedCustom = !batch && len(calls) == 1 && pendingItem.operations[0].kind == "custom" && excelSelectedTransportCall(item, historyOptions)
			pending[id] = pendingItem
			if itemID, _ := item["id"].(string); itemID != "" {
				history.identities[itemID] = true
			}
			history.count++
		case "function_call_output", "custom_tool_call_output":
			id, _ := item["call_id"].(string)
			call, exists := pending[id]
			customResult := call.wrappedCustom && item["type"] == "custom_tool_call_output" && excelHasCustomToolResultID(item["id"])
			if !exists || closed[id] || item["type"] != call.outputType && !customResult {
				return history, excelProtocolRepairFailure("history")
			}
			closed[id] = true
			if _, exists := item["output"]; !exists {
				return history, excelProtocolRepairFailure("history")
			}
			history.operations = append(history.operations, call.operations...)
		}
	}
	for id := range pending {
		if !closed[id] {
			return history, excelProtocolRepairFailure("history")
		}
	}
	return history, nil
}

func excelRepairMessage(text string) map[string]any {
	return map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": text}}}
}

func excelBuildProtocolRepairRequest(prepared []byte, failed *excelHiddenRound, calls []map[string]any, unknown, regenerate bool, opts excelToolOptions) ([]byte, error) {
	var request map[string]any
	if opts.dashboard.decodeTool("repair_request_json", "", prepared, &request) != nil || request == nil {
		return nil, excelProtocolRepairFailure("request")
	}
	input, ok := request["input"].([]any)
	if !ok {
		return nil, excelProtocolRepairFailure("history")
	}
	// Preserve the complete suffix of control-plane entries in its original order.
	end := len(input)
	for end > 0 {
		item, _ := input[end-1].(map[string]any)
		if item["type"] != "compaction_trigger" && item["type"] != "context_management" {
			break
		}
		end--
	}
	next := append([]any{}, input[:end]...)
	if !regenerate {
		next = append(next, failed.Output...)
		code := "invalid_client_tool_transport"
		if unknown {
			code = "unknown_client_tool"
		}
		feedback, _ := json.Marshal(map[string]any{"executed": false, "error": map[string]any{"code": code, "message": "The client tool call was rejected before execution."}})
		for _, call := range calls {
			id := call["call_id"].(string)
			next = append(next, map[string]any{"type": "function_call_output", "id": "fco_" + excelDigest([]any{id, len(next)})[:32], "call_id": id, "output": string(feedback)})
		}
	}
	instruction := fmt.Sprintf("The previous batch was NOT executed. Correct only transport formatting: return exactly %d run_officejs wrappers, in the same order, with the same declared targets and operations. Preserve all original function argument values and opaque custom input, including whitespace. Keep valid siblings unchanged. Use the existing client catalog and argument schemas. Do not add operations or commentary and do not execute code.", len(calls))
	if unknown {
		instruction = "The rejected client tool was NOT executed and is absent from the current client catalog. Continue the original task using at most one declared tool with its documented run_officejs transport and full schema. Do not invent tools, repeat historical identities or completed operations, or treat the rejected draft as executed. If no declared tool can perform the task, explain the limitation."
		if !regenerate {
			instruction += " This continuation must return exactly one new wrapper and must not repeat commentary."
		}
	}
	instruction += " Use only the selected " + string(opts.Protocol) + " protocol; do not switch transport protocols."
	if opts.Protocol == ExcelToolProtocolRAW {
		instruction += " Reuse the current developer runtime nonce for new calls."
	}
	next = append(next, excelRepairMessage(instruction))
	next = append(next, input[end:]...)
	request["input"] = next
	metadata, _ := request["metadata"].(map[string]any)
	if metadata == nil {
		return nil, excelProtocolRepairFailure("metadata")
	}
	iteration, ok := metadata["agent_iteration"].(string)
	if !ok {
		return nil, excelProtocolRepairFailure("iteration")
	}
	value, err := strconv.Atoi(iteration)
	if err != nil || value < 0 || value == int(^uint(0)>>1) {
		return nil, excelProtocolRepairFailure("iteration")
	}
	metadata["agent_iteration"] = strconv.Itoa(value + 1)
	return json.Marshal(request)
}

func excelRepairOriginalIdentities(round *excelHiddenRound, catalog excelToolCatalog, opts excelToolOptions) error {
	owners := map[string]int{}
	for index, raw := range round.Output {
		item, _ := raw.(map[string]any)
		if id, _ := item["id"].(string); id != "" {
			if previous, exists := owners[id]; exists && previous != index {
				return excelProtocolRepairFailure("identity")
			}
			owners[id] = index
		}
	}
	for index, raw := range round.Output {
		item, _ := raw.(map[string]any)
		if item["type"] != "function_call" {
			continue
		}
		id := excelClientItemID(item, false)
		if calls, batch, err := decodeExcelToolBatch(item, catalog, opts); err == nil && !batch && len(calls) == 1 {
			id, _ = calls[0]["id"].(string)
		} else {
			var outer map[string]any
			if text, _ := item["arguments"].(string); decodeExcelToolJSON([]byte(text), &outer) == nil {
				var custom bool
				if opts.Protocol == ExcelToolProtocolRAW {
					summary, _ := outer["summary"].(string)
					mode, _, _, _, err := excelParseRAWMarker(summary, "")
					custom = err == nil && mode == excelTransportCustom
				}
				if custom {
					callID, _ := item["call_id"].(string)
					id = "ctc_" + excelDigest(callID)[:32]
				} else if op, err := excelRepairIntendedOperation(item, catalog, opts); err == nil && op.kind == "custom" {
					candidate := map[string]any{}
					if err := excelApplyCallIdentity(item, candidate, catalog[op.name], true, false); err != nil {
						return excelProtocolRepairFailure("identity")
					}
					id, _ = candidate["id"].(string)
				}
			}
		}
		if previous, exists := owners[id]; exists && previous != index {
			return excelProtocolRepairFailure("identity")
		}
		owners[id] = index
	}
	return nil
}

// The header wait also observes the upstream inactivity bound. The unbuffered
// handoff ensures a response arriving after cancellation has its body closed.
func excelRequestProtocolRepair(ctx context.Context, request func(context.Context, []byte) (io.ReadCloser, error), body []byte, activityTimeout time.Duration) (io.ReadCloser, error) {
	if activityTimeout <= 0 || activityTimeout > excelHiddenActivityTimeout {
		activityTimeout = excelHiddenActivityTimeout
	}
	requestCtx, cancel := context.WithCancel(ctx)
	type result struct {
		source io.ReadCloser
		err    error
	}
	ready := make(chan result)
	go func() {
		source, err := request(requestCtx, body)
		select {
		case ready <- result{source, err}:
		case <-requestCtx.Done():
			if source != nil {
				_ = source.Close()
			}
		}
	}()
	timer := time.NewTimer(activityTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	case <-timer.C:
		cancel()
		return nil, fmt.Errorf("Excel correction upstream activity timeout")
	case value := <-ready:
		if value.source == nil || value.err != nil {
			cancel()
			return value.source, value.err
		}
		return &excelRepairResponseBody{ReadCloser: value.source, cancel: cancel}, nil
	}
}

type excelRepairResponseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *excelRepairResponseBody) Close() error {
	if attempt, ok := b.ReadCloser.(*excelDashboardAttemptBody); ok {
		finish := exceldashboard.BeginResponseClose(attempt.ctx, attempt.number)
		defer finish()
	}
	b.cancel()
	return b.ReadCloser.Close()
}

func excelRepairProtocol(ctx context.Context, original *excelHiddenRound, validationErr error, cfg excelProtocolRepairConfig) (_ *excelHiddenRound, resultErr error) {
	evidence := cfg.Options.dashboard
	defer func() { evidence.diagnostic().report("protocol_repair", "", nil, resultErr) }()
	if original == nil {
		return nil, excelProtocolRepairFailure("ineligible")
	}
	failure := &excelHiddenRound{Usage: cloneExcelObject(original.Usage), Terminal: "response.failed"}
	if cfg.Request == nil || len(cfg.Catalog) == 0 || cfg.Options.toolsDisabled || validationErr == nil {
		return failure, excelProtocolRepairFailure("ineligible")
	}
	originalCalls, err := excelRepairWrappers(original)
	if err != nil {
		return failure, excelProtocolRepairFailure("ineligible")
	}
	if !cfg.Options.parallel && len(originalCalls) > 1 {
		return failure, excelProtocolRepairFailure("parallel")
	}
	identityOptions := cfg.Options
	identityOptions.dashboard = excelDashboardEvidence{}
	if err := excelRepairOriginalIdentities(original, cfg.Catalog, identityOptions); err != nil {
		return failure, err
	}
	var unknownError excelUnknownToolWrapperError
	unknown := errors.As(validationErr, &unknownError)
	if !unknown && !excelFormatRepairError(validationErr) {
		return failure, excelProtocolRepairFailure("ineligible")
	}
	history, err := excelSummarizeRepairHistory(cfg.PreparedBody, cfg.Catalog, cfg.Options)
	if err != nil {
		return failure, err
	}
	regenerate := unknown && history.count == 0
	limit := 2
	var intended []excelRepairOperation
	if unknown {
		limit = 1
		if len(originalCalls) != 1 || len(original.Output) == 0 || !reflect.DeepEqual(original.Output[len(original.Output)-1], originalCalls[0]) {
			return failure, excelProtocolRepairFailure("unknown_boundary")
		}
	} else {
		for _, call := range originalCalls {
			op, err := excelRepairIntendedOperation(call, cfg.Catalog, cfg.Options)
			if err != nil {
				cfg.Options.dashboardCall(call, "").report("repair_original_operation", "/arguments", excelDashboardNativePayload(call), err)
				return failure, excelProtocolRepairFailure("operation")
			}
			if op.kind == "function" {
				if err := validateExcelToolArguments(op.name, op.arguments, cfg.Options.compiledSchemas, cfg.Options.dashboardCall(call, op.name)); err != nil {
					return failure, excelProtocolRepairFailure("validation")
				}
			}
			intended = append(intended, op)
		}
	}
	prepared, failed, failedCalls := cfg.PreparedBody, original, originalCalls
	var correctionPrompt string
	for attempt := 0; attempt < limit; attempt++ {
		if cfg.CanRepair != nil && !cfg.CanRepair() {
			return failure, excelProtocolRepairFailure("published_prefix")
		}
		if ctx.Err() != nil {
			return failure, excelProtocolRepairFailure("cancelled")
		}
		repairOptions := cfg.Options
		repairOptions.dashboard = evidence
		body, err := excelBuildProtocolRepairRequest(prepared, failed, failedCalls, unknown, regenerate, repairOptions)
		if err != nil {
			return failure, err
		}
		readOptions := cfg.ReadOptions
		timeout := readOptions.HardTimeout
		if timeout < excelHiddenActivityTimeout {
			timeout = excelHiddenActivityTimeout
		}
		readOptions.HardDeadline = time.Now().Add(timeout)
		roundCtx, cancel := context.WithDeadline(ctx, readOptions.HardDeadline)
		roundCtx, correctionPrompt = excelDashboardWithRepairPrompt(roundCtx, body, correctionPrompt)
		var sendAttempt atomic.Int64
		roundCtx = exceldashboard.WithAttemptObserver(roundCtx, func(number int) { sendAttempt.Store(int64(number)) })
		source, err := excelRequestProtocolRepair(roundCtx, cfg.Request, body, readOptions.ActivityTimeout)
		evidence = excelDashboardObserve(roundCtx)
		evidence.attempt = int(sendAttempt.Load())
		if err != nil {
			evidence.diagnostic().report("repair_send", "", nil, err)
			if source != nil {
				_ = source.Close()
			}
			cancel()
			return failure, excelProtocolRepairFailure("request")
		}
		corrected, readErr := excelReadHiddenRound(roundCtx, source, readOptions)
		cancel()
		evidence = evidence.forBody(source)
		repairOptions.dashboard = evidence
		if corrected != nil {
			merged, usageErr := excelUsageSum(failure.Usage, corrected.Usage)
			if usageErr != nil {
				return failure, excelProtocolRepairFailure("usage")
			}
			failure.Usage = merged
		}
		if readErr != nil {
			return failure, excelProtocolRepairFailure("read")
		}
		if corrected == nil || !corrected.validated || corrected.Terminal != "response.completed" || corrected.NativeExecution {
			return failure, excelProtocolRepairFailure("terminal")
		}
		_, _, _, validation := prepareExcelOutput(corrected.Output, cfg.Catalog, repairOptions)
		if readOptions.ValidationError != nil {
			if observed := readOptions.ValidationError(); observed != nil {
				validation = observed
			}
		}
		if unknown {
			if validation != nil {
				return failure, excelProtocolRepairFailure("validation")
			}
			var calls []map[string]any
			for _, raw := range corrected.Output {
				item, _ := raw.(map[string]any)
				if excelHiddenNativeExecution(item) {
					return failure, excelProtocolRepairFailure("native_execution")
				}
				if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
					calls = append(calls, item)
				}
			}
			if len(calls) > 1 || (!regenerate && len(calls) != 1) {
				return failure, excelProtocolRepairFailure("count")
			}
			for _, call := range calls {
				if !excelSelectedTransportCall(call, cfg.Options) {
					return failure, excelProtocolRepairFailure("wrapper")
				}
				mapped, batch, err := decodeExcelToolBatch(call, cfg.Catalog, identityOptions)
				if err != nil || batch || len(mapped) != 1 {
					return failure, excelProtocolRepairFailure("validation")
				}
				for _, identity := range []any{call["id"], call["call_id"], mapped[0]["id"], mapped[0]["call_id"]} {
					if value, ok := identity.(string); ok && history.identities[value] {
						return failure, excelProtocolRepairFailure("history_identity")
					}
				}
				op, err := excelRepairOperationOf(mapped[0])
				if err != nil {
					return failure, excelProtocolRepairFailure("operation")
				}
				for _, old := range history.operations {
					if op.equal(old) {
						return failure, excelProtocolRepairFailure("duplicate_operation")
					}
				}
			}
			corrected.Usage = cloneExcelObject(failure.Usage)
			corrected.Response = cloneExcelObject(corrected.Response)
			corrected.Response["usage"] = corrected.Usage
			return corrected, nil
		}
		calls, err := excelRepairWrappers(corrected)
		if err != nil || len(calls) != len(originalCalls) {
			return failure, excelProtocolRepairFailure("count")
		}
		for i, call := range calls {
			op, err := excelRepairIntendedOperation(call, cfg.Catalog, repairOptions)
			if err != nil || !intended[i].equal(op) {
				repairOptions.dashboardCall(call, "").report("repair_corrected_operation", "/arguments", excelDashboardNativePayload(call), err)
				return failure, excelProtocolRepairFailure("operation")
			}
		}
		if validation == nil {
			// Retain the original response identity and non-tool slots. Commentary
			// from correction rounds is private, including reasoning/refusal.
			accepted := &excelHiddenRound{Response: cloneExcelObject(original.Response), Usage: cloneExcelObject(failure.Usage), Terminal: "response.completed", validated: true, dashboard: evidence}
			index := 0
			for _, raw := range original.Output {
				item, _ := raw.(map[string]any)
				if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
					accepted.Output = append(accepted.Output, calls[index])
					index++
				} else {
					accepted.Output = append(accepted.Output, raw)
				}
			}
			accepted.Response["output"], accepted.Response["usage"] = accepted.Output, accepted.Usage
			repairOptions.dashboard = excelDashboardEvidence{}
			if _, _, _, err := prepareExcelOutput(accepted.Output, cfg.Catalog, repairOptions); err != nil {
				evidence.report("repair_accepted_output", "", accepted.Output, err)
				return failure, excelProtocolRepairFailure("validation")
			}
			return accepted, nil
		}
		if !excelFormatRepairError(validation) {
			return failure, excelProtocolRepairFailure("validation")
		}
		prepared, failed, failedCalls = body, corrected, calls
	}
	return failure, excelProtocolRepairFailure("exhausted")
}
