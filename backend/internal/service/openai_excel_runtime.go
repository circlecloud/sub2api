package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

func freezeExcelRequestSettings(account *Account, settings OpenAIExcelSettings) *Account {
	projection := *account
	settings.ToolFilter = settings.ToolFilter.Clone()
	projection.excelSettings = &settings
	return &projection
}

func excelRequestSettings(ctx context.Context, settings *SettingService, account *Account) OpenAIExcelSettings {
	if account != nil && account.excelSettings != nil {
		snapshot := *account.excelSettings
		snapshot.ToolFilter = snapshot.ToolFilter.Clone()
		return snapshot
	}
	return settings.GetOpenAIExcelSettings(ctx)
}

// Exhaustion is a downstream hint, independent of account failover policy.
// The stream adapter and the public writer may run on different goroutines.
type excelRetryExhaustion struct{ exhausted atomic.Bool }

const excelRetryExhaustionKey = "excel_retry_exhaustion"
const excelTextStreamStateKey = "excel_text_stream_state"
const excelUpstreamAttemptKey = "excel_upstream_attempt"

// A fresh pointer identifies each actual Excel adapter attempt, including
// same-account retries. It is invalidated at service entry and account selection.
type excelUpstreamAttempt struct {
	accountID   int64
	eventsStart int
	final       *OpsUpstreamErrorEvent
	historical  map[*OpsUpstreamErrorEvent]bool
}

type excelUpstreamDiagnostic struct {
	status    int
	headers   http.Header
	body      []byte
	cause     error
	confirmed bool
}

// Parsing/retry goroutines only collect bounded facts. The request owner drains
// them into the existing Ops path after those goroutines have stopped.
type excelUpstreamDiagnostics struct {
	mu       sync.Mutex
	failures []*excelUpstreamDiagnostic
	final    *excelUpstreamDiagnostic
	sealed   bool
}

// Commit selected metadata and policy only while this repair still owns the
// request. seal and cancellation make late callback results inert.
func (d *excelUpstreamDiagnostics) accept(ctx context.Context, commit func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sealed || ctx.Err() != nil {
		return false
	}
	commit()
	return true
}

func (d *excelUpstreamDiagnostics) rememberFinal(status int, headers http.Header, body []byte, cause error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.sealed {
		d.final = &excelUpstreamDiagnostic{status: status, headers: headers.Clone(), body: append([]byte(nil), body...), cause: cause}
	}
}

func (d *excelUpstreamDiagnostics) seal() *excelUpstreamDiagnostic {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sealed = true
	return d.final
}

// Hidden repair rounds translate transport/read failures into local tool
// failures. Observe ordinary read causes before that translation, but exclude
// the scanner error caused by our own normal terminal close.
type excelDiagnosticReadCloser struct {
	io.ReadCloser
	closed  atomic.Bool
	observe func(error)
}

func (r *excelDiagnosticReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && err != io.EOF && !r.closed.Load() {
		r.observe(err)
	}
	return n, err
}

func (r *excelDiagnosticReadCloser) Close() error {
	r.closed.Store(true)
	return r.ReadCloser.Close()
}

func (d *excelUpstreamDiagnostics) stage(status int, headers http.Header, body []byte, cause error) func(bool) {
	diagnostic := &excelUpstreamDiagnostic{status: status, headers: headers.Clone(), body: append([]byte(nil), body...), cause: cause}
	d.mu.Lock()
	if d.sealed {
		d.mu.Unlock()
		return func(bool) {}
	}
	d.failures = append(d.failures, diagnostic)
	d.mu.Unlock()
	return func(attempted bool) {
		d.mu.Lock()
		diagnostic.confirmed = attempted
		d.mu.Unlock()
	}
}

func (d *excelUpstreamDiagnostics) remember(status int, headers http.Header, body []byte, cause error) {
	d.stage(status, headers, body, cause)(true)
}

func (d *excelUpstreamDiagnostics) drain() []excelUpstreamDiagnostic {
	d.mu.Lock()
	defer d.mu.Unlock()
	var failures []excelUpstreamDiagnostic
	for _, diagnostic := range d.failures {
		if diagnostic.confirmed {
			failures = append(failures, *diagnostic)
		}
	}
	d.failures = nil
	return failures
}

func beginExcelUpstreamAttempt(c *gin.Context, account *Account) *excelUpstreamAttempt {
	if c == nil || account == nil || !account.IsBasispointsExcelShadow() {
		return nil
	}
	events, _ := c.Get(OpsUpstreamErrorsKey)
	previous, _ := events.([]*OpsUpstreamErrorEvent)
	attempt := &excelUpstreamAttempt{accountID: account.ID, eventsStart: len(previous)}
	c.Set(excelUpstreamAttemptKey, attempt)
	return attempt
}

func ensureExcelUpstreamAttempt(c *gin.Context, account *Account) {
	value, _ := c.Get(excelUpstreamAttemptKey)
	attempt, _ := value.(*excelUpstreamAttempt)
	if attempt == nil || attempt.accountID != account.ID {
		beginExcelUpstreamAttempt(c, account)
	}
}

// ClearExcelFinalUpstreamDiagnostic retires only Excel's attempt marker; the
// existing Ops event history and all other providers' state are untouched.
func ClearExcelFinalUpstreamDiagnostic(c *gin.Context) {
	if c != nil {
		c.Set(excelUpstreamAttemptKey, (*excelUpstreamAttempt)(nil))
	}
}

// ExcelFinalUpstreamDiagnostic is valid only while its exact final event still
// owns the selected attempt. Neither an old account nor a later auth event may
// inherit Excel's final diagnostic priority.
func ExcelFinalUpstreamDiagnostic(c *gin.Context) *OpsUpstreamErrorEvent {
	if c == nil {
		return nil
	}
	value, _ := c.Get(excelUpstreamAttemptKey)
	attempt, _ := value.(*excelUpstreamAttempt)
	if attempt == nil || attempt.final == nil || attempt.final.Stage == string(GatewayFailureStageAccountAuth) {
		return nil
	}
	if selected, ok := c.Get("ops_account_id"); ok && selected != attempt.accountID {
		return nil
	}
	value, _ = c.Get(OpsUpstreamErrorsKey)
	events, _ := value.([]*OpsUpstreamErrorEvent)
	for i := len(events) - 1; i >= 0; i-- {
		if events[i] != nil {
			if events[i] == attempt.final && events[i].AccountID == attempt.accountID {
				return events[i]
			}
			break
		}
	}
	return nil
}

// BindExcelFinalUpstreamDiagnostic is used at the Excel-owned registration
// boundary, after the event has entered the existing Ops list.
func BindExcelFinalUpstreamDiagnostic(c *gin.Context, account *Account, event *OpsUpstreamErrorEvent) {
	if c == nil || account == nil || !account.IsBasispointsExcelShadow() || event == nil || event.AccountID != account.ID {
		return
	}
	value, _ := c.Get(excelUpstreamAttemptKey)
	attempt, _ := value.(*excelUpstreamAttempt)
	if attempt == nil {
		attempt = beginExcelUpstreamAttempt(c, account)
	}
	if attempt.accountID == account.ID {
		attempt.final = event
	}
}

// Register on the HTTP owner, never on the stream parser goroutine. Enrich an
// event created by the shared handler rather than counting the same failure twice.
func (s *OpenAIGatewayService) recordExcelUpstreamDiagnostic(ctx context.Context, c *gin.Context, account *Account, status int, headers http.Header, body []byte, cause error, passthrough bool, historical ...bool) {
	if c == nil || account == nil || !account.IsBasispointsExcelShadow() || errors.Is(cause, context.Canceled) || ctx.Err() != nil {
		return
	}
	value, _ := c.Get(excelUpstreamAttemptKey)
	attempt, _ := value.(*excelUpstreamAttempt)
	if attempt == nil || attempt.accountID != account.ID {
		attempt = beginExcelUpstreamAttempt(c, account)
	}
	body = s.redactAgentIdentitySensitiveBody(ctx, account, body)
	message := extractUpstreamErrorMessage(body)
	if message == "" && cause != nil {
		message = cause.Error()
	}
	message = truncateString(sanitizeUpstreamErrorMessage(message), 2048)
	if message == "" {
		return
	}
	detail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		limit := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if limit <= 0 {
			limit = 2048
		}
		detail = truncateString(string(body), limit)
	}
	value, _ = c.Get(OpsUpstreamErrorsKey)
	events, _ := value.([]*OpsUpstreamErrorEvent)
	var event *OpsUpstreamErrorEvent
	for i := len(events) - 1; i >= attempt.eventsStart && len(historical) == 0; i-- {
		candidate := events[i]
		if candidate != nil && !attempt.historical[candidate] && candidate.AccountID == account.ID && candidate.Stage == "" && (headers.Get("x-request-id") == "" || candidate.UpstreamRequestID == headers.Get("x-request-id")) {
			copy := *candidate
			copy.UpstreamStatusCode, copy.Message, copy.Detail = status, message, detail
			copy.UpstreamRequestID = headers.Get("x-request-id")
			event = &copy
			events = append([]*OpsUpstreamErrorEvent(nil), events...)
			events = append(append(events[:i:i], events[i+1:]...), event)
			c.Set(OpsUpstreamErrorsKey, events)
			break
		}
	}
	if event == nil {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
			ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account), Passthrough: passthrough,
			UpstreamStatusCode: status, UpstreamRequestID: headers.Get("x-request-id"),
			UpstreamURL: GetActualOpenAIUpstreamEndpoint(c), Kind: "upstream_error", Message: message, Detail: detail,
		})
		value, _ = c.Get(OpsUpstreamErrorsKey)
		events, _ = value.([]*OpsUpstreamErrorEvent)
		event = events[len(events)-1]
	}
	// Explicitly replace unknown/empty values as well, so an old attempt cannot
	// supply a fabricated status or body through setOpsUpstreamError's fill logic.
	c.Set(OpsUpstreamStatusCodeKey, status)
	c.Set(OpsUpstreamErrorMessageKey, message)
	c.Set(OpsUpstreamErrorDetailKey, detail)
	if len(historical) > 0 {
		if attempt.historical == nil {
			attempt.historical = make(map[*OpsUpstreamErrorEvent]bool)
		}
		attempt.historical[event] = true
	}
	BindExcelFinalUpstreamDiagnostic(c, account, event)
}

func excelTextGatewayFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, _ := c.Get(excelTextStreamStateKey)
	state, _ := value.(*excelStreamState)
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.gatewayFailure
}

func excelTextDeclaredTools(c *gin.Context, account *Account) [][]any {
	value, _ := c.Get(excelUpstreamAttemptKey)
	attempt, _ := value.(*excelUpstreamAttempt)
	if attempt == nil || account == nil || attempt.accountID != account.ID || !account.IsBasispointsExcelShadow() {
		return nil
	}
	value, _ = c.Get(excelTextStreamStateKey)
	state, _ := value.(*excelStreamState)
	if state == nil {
		return nil
	}
	return [][]any{state.declared}
}

func excelTextRequest(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, exists := c.Get(excelTextStreamStateKey)
	return exists && value != nil
}

func excelTextFailureResponse(c *gin.Context) map[string]any {
	if c == nil {
		return nil
	}
	value, _ := c.Get(excelTextStreamStateKey)
	state, _ := value.(*excelStreamState)
	if state == nil {
		return nil
	}
	_, response, _, _ := state.snapshot()
	return response
}

// ResetExcelRetryExhaustion starts a new account attempt without retaining a
// previous Excel account's downstream hint.
func ResetExcelRetryExhaustion(c *gin.Context) {
	if c != nil {
		c.Set(excelRetryExhaustionKey, (*excelRetryExhaustion)(nil))
		c.Set(excelTextStreamStateKey, nil)
		ClearExcelFinalUpstreamDiagnostic(c)
	}
}

// ExcelRetryExhausted reports a client hint, not gateway retry eligibility.
func ExcelRetryExhausted(c *gin.Context) bool { return excelRetryExhausted(c) }

func excelRetryExhausted(c *gin.Context) bool {
	if c == nil || c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	value, _ := c.Get(excelRetryExhaustionKey)
	state, _ := value.(*excelRetryExhaustion)
	return state != nil && state.exhausted.Load()
}

type excelRetryHTTPError struct {
	retryExhausted bool
	receivedHTTP   bool // false for an explicit status carried inside accepted SSE
	status         int
	headers        http.Header
	body           []byte
}

func (e *excelRetryHTTPError) Error() string {
	return fmt.Sprintf("Excel retry HTTP status %d", e.status)
}

// Account only explicit automatic-retry waits; network and business-output timeouts
// keep their existing budgets. The completion channel lets the SSE timer pause.
type excelRetryWaitState struct {
	mu      sync.Mutex
	elapsed time.Duration
	started time.Time
	done    chan struct{}
}

func (s *excelRetryWaitState) begin() func() {
	s.mu.Lock()
	s.started = time.Now()
	s.done = make(chan struct{})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.elapsed += time.Since(s.started)
		s.started = time.Time{}
		close(s.done)
		s.done = nil
		s.mu.Unlock()
	}
}

func (s *excelRetryWaitState) snapshot() (time.Duration, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	elapsed := s.elapsed
	if !s.started.IsZero() {
		elapsed += time.Since(s.started)
	}
	return elapsed, s.done
}

// Per-request options are immutable; retry consumption belongs to the request.
type excelStreamRuntime struct {
	settings       OpenAIExcelSettings
	wait           *excelRetryWaitState
	count          func([]any) (map[string]any, error)
	headers        func() http.Header
	observeOutput  func([]byte, string)
	diagnose       func(int, http.Header, []byte, error) func(bool)
	retry          func(context.Context, http.Header) (io.ReadCloser, error)
	exhaustion     *excelRetryExhaustion
	protocolRepair func(context.Context, []byte) (io.ReadCloser, error)
	preparedBody   func() []byte
	hardTimeout    time.Duration
	keepalive      time.Duration
}

func excelEventHasMeasuredUsage(event map[string]any) bool {
	response, _ := event["response"].(map[string]any)
	usage, _ := response["usage"].(map[string]any)
	return excelUsagePresent(usage)
}

func excelRetryHTTPStatus(status int, configured []int) bool {
	if status < 400 || status > 599 {
		return false
	}
	for _, code := range configured {
		if code == status {
			return true
		}
	}
	return false
}

// Rate-limit attribution remains independent of configurable retry eligibility.
func excelRateLimitHeaders(event map[string]any) (http.Header, bool) {
	return excelRetrySSEHeaders(event, []string{"rate_limit_exceeded"})
}

func excelRetrySSEHeaders(event map[string]any, configured []string) (http.Header, bool) {
	typ, _ := event["type"].(string)
	root := event
	if typ == "response.failed" {
		root, _ = event["response"].(map[string]any)
	} else if typ != "error" {
		return nil, false
	}
	detail, _ := root["error"].(map[string]any)
	if detail == nil && typ == "error" {
		detail = root
	}
	code, ok := detail["code"].(string)
	matched := false
	for _, candidate := range configured {
		if ok && code != "" && code == candidate {
			matched = true
			break
		}
	}
	if !matched {
		return nil, false
	}
	return excelSafeRetryHeaders(event, root, detail), true
}

func excelRetryDelay(seconds int, headers http.Header) time.Duration {
	delay := time.Duration(seconds) * time.Second
	if ms, err := strconv.ParseFloat(strings.TrimSpace(headers.Get("retry-after-ms")), 64); err == nil && ms >= 0 && ms < float64(1<<63)/float64(time.Millisecond) {
		if hint := time.Duration(ms * float64(time.Millisecond)); hint > delay {
			delay = hint
		}
		return delay
	}
	now := time.Now()
	if reset := parseRetryAfterResetTime(headers, now); reset != nil {
		if hint := reset.Sub(now); hint > delay {
			delay = hint
		}
	}
	return delay
}

func excelWaitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Only semantic native output is counted. Snapshots have already been reconciled.
func excelEstimateUsage(request []byte, model string, output []any) (map[string]any, error) {
	var req openAIInputTokensCountRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	req.Model = model
	input, err := estimateOpenAIInputTokens(req)
	if err != nil {
		return nil, err
	}
	codec, err := openAIInputTokensCodecForModel(model)
	if err != nil {
		return nil, err
	}
	var extra func(any, bool) (int, error)
	extra = func(value any, encryptedOnly bool) (int, error) {
		total := 0
		switch value := value.(type) {
		case []any:
			for _, child := range value {
				n, e := extra(child, encryptedOnly)
				if e != nil {
					return 0, e
				}
				total += n
			}
		case map[string]any:
			partType, _ := value["type"].(string)
			inputTextOmitted := partType != "input_text" && partType != "output_text" && partType != "text"
			for key, child := range value {
				include := key == "encrypted_content" || key == "input" || key == "refusal" || (key == "text" && (!encryptedOnly || inputTextOmitted)) || (!encryptedOnly && (key == "name" || key == "arguments"))
				if text, ok := child.(string); ok && include {
					if key == "encrypted_content" {
						total += utf8.RuneCountInString(text)
						continue
					}
					n, e := codec.Count(text)
					if e != nil {
						return 0, e
					}
					total += n
				} else if key == "content" || key == "summary" {
					n, e := extra(child, encryptedOnly && key != "summary")
					if e != nil {
						return 0, e
					}
					total += n
				}
			}
		}
		return total, nil
	}
	var raw map[string]any
	if err = json.Unmarshal(request, &raw); err != nil {
		return nil, err
	}
	// Supplement fields omitted by the shared typed input estimator: encrypted
	// reasoning, summaries, custom input and non-message text parts.
	encrypted, err := extra(raw["input"], true)
	if err != nil {
		return nil, err
	}
	input += encrypted
	out, err := extra(output, false)
	if err != nil {
		return nil, err
	}
	// Local completion classifies system prompts as cache reads and all remaining
	// input as cache writes. These are estimates, not upstream cache measurements.
	systemInput := []any{}
	if items, ok := raw["input"].([]any); ok {
		for _, value := range items {
			item, ok := value.(map[string]any)
			if !ok {
				continue
			}
			role, _ := item["role"].(string)
			kind, _ := item["type"].(string)
			if (kind == "" || kind == "message") && (role == "system" || role == "developer") {
				systemInput = append(systemInput, item)
			}
		}
	}
	systemRaw, err := json.Marshal(systemInput)
	if err != nil {
		return nil, err
	}
	cached, err := estimateOpenAIInputTokens(openAIInputTokensCountRequest{Model: model, Instructions: req.Instructions, Input: systemRaw})
	if err != nil {
		return nil, err
	}
	systemExtra, err := extra(systemInput, true)
	if err != nil {
		return nil, err
	}
	cached += systemExtra
	if input < 0 || out < 0 || cached < 0 || cached > input {
		return nil, fmt.Errorf("invalid Excel token count")
	}
	return map[string]any{
		"input_tokens": input, "output_tokens": out, "total_tokens": input + out,
		"input_tokens_details": map[string]any{"cached_tokens": cached, "cache_write_tokens": input - cached},
	}, nil
}
