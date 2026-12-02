package service

import (
	"context"
	"encoding/json"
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

// Exhaustion is a downstream hint, independent of account failover policy.
// The stream adapter and the public writer may run on different goroutines.
type excelRetryExhaustion struct{ exhausted atomic.Bool }

const excelRetryExhaustionKey = "excel_retry_exhaustion"
const excelTextStreamStateKey = "excel_text_stream_state"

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
