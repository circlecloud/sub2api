package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"

	"github.com/google/uuid"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/tidwall/gjson"
)

// Only completed assistant items are algorithm inputs. Response model names are diagnostic.
type intelligenceResponse struct {
	targetCount   int
	receivedCount int
	looseMode     bool
	strictSIWC    bool
	parseCount    func(string) int
	onCount       func(int)
	cancelTarget  context.CancelFunc
	targetStopped bool
	model         string
	responseModel string
	complete      bool
	failure       string
	httpStatus    int
	retryAfter    string
	text          strings.Builder
	items         []intelligenceResponseItem
	previewItems  []intelligencePreviewItem
	preview       strings.Builder
	onDelta       func(string) error
	onProgress    func()
	readError     error
	stopped       bool
	usage         IntelligenceUsage
	costUsage     OpenAIUsage
	usageComplete bool
	serviceTier   string
	responseID    string
	terminalCount int
	terminalTypes map[string]int
	statuses      map[string]int
	outputTypes   map[string]int
	roles         map[string]int
}

type intelligenceResponseItem struct {
	id, index, text string
}

type intelligencePreviewItem struct {
	id, index, role, kind string
	done                  bool
	progressEligible      bool
}

func intelligenceProgressIdentity(id, index gjson.Result) bool {
	if id.Exists() && (id.Type != gjson.String || len(id.String()) > 1024) {
		return false
	}
	if index.Exists() && (index.Type != gjson.Number || index.Float() < 0 || index.Float() != float64(index.Int())) {
		return false
	}
	return id.String() != "" || index.Exists()
}

// Preview identities must be announced before text can be displayed. They never
// contribute to the algorithm's completed-item text.
func (r *intelligenceResponse) consumePreview(event gjson.Result) {
	typ := event.Get("type").String()
	if typ != "response.output_item.added" && typ != "response.output_item.done" && typ != "response.output_text.delta" {
		return
	}
	id, index := event.Get("item.id").String(), event.Get("output_index").String()
	if typ == "response.output_text.delta" {
		id = event.Get("item_id").String()
	}
	if len(id) > 1024 || len(index) > 32 {
		r.failure = "response_error"
		return
	}
	matched := -1
	for i, previous := range r.previewItems {
		if (id != "" && previous.id == id) || (index != "" && previous.index == index) {
			if matched >= 0 || (id != "" && previous.id != "" && previous.id != id) || (index != "" && previous.index != "" && previous.index != index) {
				r.failure = "response_error"
				return
			}
			matched = i
		}
	}
	if typ != "response.output_text.delta" {
		item := intelligencePreviewItem{id: id, index: index, role: event.Get("item.role").String(), kind: event.Get("item.type").String(), done: typ == "response.output_item.done"}
		if matched >= 0 {
			previous := &r.previewItems[matched]
			if previous.role != item.role || previous.kind != item.kind {
				r.failure = "response_error"
				return
			}
			previous.done = previous.done || item.done
			if id != "" {
				previous.id = id
			}
			if index != "" {
				previous.index = index
			}
		} else if id != "" || index != "" {
			if len(r.previewItems) >= 1024 {
				r.failure = "output_budget_exceeded"
				return
			}
			// Only a newly announced, identified assistant/reasoning item is
			// progress. Created events, tools and duplicate announcements are not.
			status := event.Get("item.status").String()
			item.progressEligible = intelligenceProgressIdentity(event.Get("item.id"), event.Get("output_index")) &&
				((item.kind == "message" && item.role == "assistant") || (item.kind == "reasoning" && item.role == "")) &&
				(status == "" || status == "in_progress" || status == "completed")
			r.previewItems = append(r.previewItems, item)
			if typ == "response.output_item.added" && item.progressEligible {
				r.progress()
			}
		}
		return
	}
	if matched < 0 || r.failure != "" || r.complete || r.stopped {
		return
	}
	item := r.previewItems[matched]
	if item.role != "assistant" || item.kind != "message" || item.done {
		return
	}
	delta := event.Get("delta")
	if delta.Type != gjson.String || delta.String() == "" {
		return
	}
	value := delta.String()
	if r.preview.Len()+len(value) > 256<<10 {
		r.failure = "output_budget_exceeded"
		return
	}
	r.preview.WriteString(value)
	if item.progressEligible && intelligenceProgressIdentity(event.Get("item_id"), event.Get("output_index")) {
		r.progress()
	}
	if r.onDelta != nil && r.onDelta(value) != nil {
		r.failure, r.stopped = "cancelled", true
	}
}

// Upstream strings are reduced to fixed buckets before entering diagnostic logs.
func intelligenceCount(counts *map[string]int, value string, allowed ...string) {
	key := "other"
	if value == "" {
		key = "missing"
	} else {
		for _, candidate := range allowed {
			if value == candidate {
				key = candidate
				break
			}
		}
	}
	if *counts == nil {
		*counts = make(map[string]int)
	}
	(*counts)[key]++
}

func (r *intelligenceResponse) logSample(ctx context.Context, logger *slog.Logger, roundID, trigger string, accountID int64, index int, elapsed time.Duration, category string) {
	logger.InfoContext(ctx, "intelligence probe sample completed",
		"round_id", roundID, "trigger", trigger, "account_id", accountID,
		"sample_index", index, "duration_ms", elapsed.Milliseconds(), "category", category,
		"terminal_count", r.terminalCount, "terminal_types", r.terminalTypes,
		"terminal_statuses", r.statuses, "output_types", r.outputTypes, "output_roles", r.roles,
		"final_text_length", r.text.Len())
}

func (r *intelligenceResponse) consume(payload []byte) {
	if !gjson.ValidBytes(payload) {
		r.failure = "invalid_response"
		return
	}
	event := gjson.ParseBytes(payload)
	typ := event.Get("type").String()
	switch typ {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.error", "error":
		r.terminalCount++
		intelligenceCount(&r.terminalTypes, typ, "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.error", "error")
		intelligenceCount(&r.statuses, event.Get("response.status").String(), "completed", "failed", "incomplete", "cancelled", "in_progress", "queued")
		for _, item := range event.Get("response.output").Array() {
			intelligenceCount(&r.outputTypes, item.Get("type").String(), "message", "reasoning", "function_call", "custom_tool_call", "web_search_call", "computer_call", "file_search_call")
			intelligenceCount(&r.roles, item.Get("role").String(), "assistant", "user", "system", "developer", "tool")
		}
	}
	for _, path := range []string{"response.id", "response_id"} {
		if id := event.Get(path).String(); id != "" {
			if len(id) > 1024 || (r.responseID != "" && r.responseID != id) {
				r.failure = "response_error"
				return
			}
			r.responseID = id
		}
	}
	r.consumeUsage(event)
	if typ == "error" || typ == "response.error" {
		r.failure = "upstream_error"
		return
	}
	for _, field := range []string{"response.model", "model"} {
		if model := event.Get(field); model.Type == gjson.String {
			r.responseModel = model.String()
		}
	}
	completed, reason := accountTestResponseTerminal(payload)
	if reason != "" {
		r.failure = reason
	}
	if strings.Contains(typ, "function_call") || strings.Contains(typ, "custom_tool_call") {
		r.failure = "tool_call"
	}
	r.consumePreview(event)
	if typ == "response.output_item.done" {
		r.consumeItem(event)
	}
	if !completed {
		return
	}
	r.complete = true
	// Terminal snapshots validate completeness and safety, never supply text.
	for _, item := range event.Get("response.output").Array() {
		r.itemText(item, false)
	}
}

// itemText applies the same safety checks to done items and terminal metadata.
// A done event itself supplies completion when older upstreams omit item.status.
func (r *intelligenceResponse) itemText(item gjson.Result, collect bool) string {
	if item.Get("type").String() == "reasoning" {
		return ""
	}
	if item.Get("type").String() != "message" {
		r.failure = "tool_call"
		return ""
	}
	if item.Get("role").String() != "assistant" {
		return ""
	}
	if status := item.Get("status").String(); status != "" && status != "completed" {
		r.failure = "incomplete_output"
		collect = false
	}
	var text strings.Builder
	for _, part := range item.Get("content").Array() {
		if part.Get("type").String() == "refusal" {
			r.failure = "refusal"
			continue
		}
		if part.Get("type").String() != "output_text" {
			continue
		}
		valueField := part.Get("text")
		if valueField.Type != gjson.String {
			r.failure = "invalid_response"
			continue
		}
		if !collect {
			continue
		}
		value := valueField.String()
		separator := 0
		if text.Len() > 0 {
			separator = 1
		}
		if text.Len()+separator+len(value) > 256<<10 {
			r.failure = "output_budget_exceeded"
			return ""
		}
		if separator > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(value)
	}
	return text.String()
}

func (r *intelligenceResponse) consumeItem(event gjson.Result) {
	item := event.Get("item")
	text := r.itemText(item, true)
	if item.Get("type").String() != "message" || item.Get("role").String() != "assistant" {
		return
	}
	id, index := item.Get("id").String(), event.Get("output_index").String()
	if len(id) > 1024 || len(index) > 32 {
		r.failure = "response_error"
		return
	}
	if id == "" && index == "" {
		index = "0"
	}
	matched := -1
	for i := range r.items {
		previous := &r.items[i]
		if (id != "" && id == previous.id) || (index != "" && index == previous.index) {
			if matched >= 0 || (id != "" && previous.id != "" && id != previous.id) ||
				(index != "" && previous.index != "" && index != previous.index) || previous.text != text {
				r.failure = "response_error"
				return
			}
			matched = i
		}
	}
	if matched >= 0 {
		if id != "" {
			r.items[matched].id = id
		}
		if index != "" {
			r.items[matched].index = index
		}
		return
	}
	// Bound even empty items; retain the existing first-seen item ordering.
	if len(r.items) >= 1024 {
		r.failure = "output_budget_exceeded"
		return
	}
	separator := 0
	if r.text.Len() > 0 && text != "" {
		separator = 1
	}
	if r.text.Len()+separator+len(text) > 256<<10 {
		r.failure = "output_budget_exceeded"
		return
	}
	r.items = append(r.items, intelligenceResponseItem{id: id, index: index, text: text})
	if separator > 0 {
		r.text.WriteByte('\n')
	}
	r.text.WriteString(text)
	if text != "" && intelligenceProgressIdentity(item.Get("id"), event.Get("output_index")) {
		r.progress()
	}
}

func (r *intelligenceResponse) progress() {
	if r.onProgress != nil && r.failure == "" && !r.complete && !r.stopped {
		r.onProgress()
	}
}

// A trailing digit can still grow into another number in the next chunk.
func (r *intelligenceResponse) observeNumbers(final bool) {
	text := r.preview.String()
	if r.preview.Len() == 0 || (r.complete && !r.targetStopped) {
		text = r.text.String()
	}
	countText := text
	if !final && r.preview.Len() > 0 {
		countText = strings.TrimRightFunc(countText, unicode.IsDigit)
	}
	count := 0
	if r.parseCount != nil {
		count = r.parseCount(countText)
	} else if numbers := lmdetector.ParseNumbers(countText); numbers != nil {
		count = len(numbers)
	}
	if count > r.receivedCount {
		r.receivedCount = count
		if r.onCount != nil {
			r.onCount(count)
		}
	}
	// SIWC evidence requires a real completed event even when loose-mode preview
	// has reached its target. Round-level early stopping remains unchanged.
	if final || r.strictSIWC || !r.looseMode || r.targetCount <= 0 || count <= r.targetCount || r.failure != "" || r.complete || r.stopped {
		return
	}
	// This is an intentional completion of this request only, not a round stop.
	text = strings.Clone(countText)
	r.text.Reset()
	r.text.WriteString(text)
	r.complete, r.stopped, r.targetStopped = true, true, true
	if r.cancelTarget != nil {
		r.cancelTarget()
	}
}

func (r *intelligenceResponse) read(body io.Reader) {
	r.readFrames(body, r.consume)
}

// Adapt only the selected Chat Completions protocol into the existing bounded
// Responses collector. An explicit finish reason is required before finalizing.
func (r *intelligenceResponse) readChatCompletions(body io.Reader) {
	state := apicompat.NewChatCompletionsToResponsesBridgeStreamState("")
	consumeEvents := func(events []apicompat.ResponsesStreamEvent) {
		for _, event := range events {
			payload, err := json.Marshal(event)
			if err != nil {
				r.failure = "invalid_response"
				return
			}
			r.consume(payload)
		}
	}
	r.readFrames(body, func(payload []byte) {
		var chunk apicompat.ChatCompletionsChunk
		if err := json.Unmarshal(payload, &chunk); err != nil {
			r.failure = "invalid_response"
			return
		}
		value := gjson.ParseBytes(payload)
		if value.Get("error").Exists() {
			r.failure = "upstream_error"
			return
		}
		choices := value.Get("choices").Array()
		if len(choices) > 1 || (state.FinishReason != "" && len(choices) > 0) {
			r.failure = "response_error"
			return
		}
		if usage := value.Get("usage"); usage.IsObject() {
			if !intelligenceUsageCountersValid(usage) {
				r.failure = "invalid_usage"
				return
			}
			// Typed compatibility structs default missing counters to zero. Do not
			// let an incomplete snapshot become authoritative measured usage.
			if !usage.Get("prompt_tokens").Exists() || !usage.Get("completion_tokens").Exists() {
				chunk.Usage = nil
			}
		}
		for _, choice := range choices {
			if choice.Get("index").Int() != 0 || (choice.Get("delta.role").Exists() && choice.Get("delta.role").String() != "assistant") {
				r.failure = "response_error"
				return
			}
			if choice.Get("delta.refusal").String() != "" {
				r.failure = "refusal"
				return
			}
			if choice.Get("delta.tool_calls").Exists() || choice.Get("delta.function_call").Exists() {
				r.failure = "tool_call"
				return
			}
		}
		consumeEvents(apicompat.ChatCompletionsStreamChunkToResponsesEvents(&chunk, state))
	})
	if r.failure == "" && !r.stopped && state.FinishReason != "" {
		consumeEvents(apicompat.FinalizeChatCompletionsStreamToResponses(state))
	}
}

// Failed Chat requests may still report measured usage, without a successful
// choice or finish reason. Normalize only that snapshot, never their error text.
func (r *intelligenceResponse) consumeChatErrorUsage(payload []byte) {
	if !gjson.ValidBytes(payload) {
		return
	}
	event := gjson.ParseBytes(payload)
	usage := event.Get("usage")
	if !usage.Exists() {
		return
	}
	r.usageComplete = false
	if !usage.IsObject() || !usage.Get("prompt_tokens").Exists() || !usage.Get("completion_tokens").Exists() || !intelligenceUsageCountersValid(usage) {
		return
	}
	var chatUsage apicompat.ChatUsage
	if json.Unmarshal([]byte(usage.Raw), &chatUsage) != nil {
		return
	}
	normalized, err := json.Marshal(map[string]any{
		"type": "error",
		"response": map[string]any{
			"usage":        apicompat.ChatUsageToResponsesUsage(&chatUsage),
			"service_tier": event.Get("service_tier").String(),
		},
	})
	if err == nil {
		r.consumeUsage(gjson.ParseBytes(normalized))
	}
}

func (r *intelligenceResponse) readFrames(body io.Reader, consume func([]byte)) {
	const maxBody = 4 << 20
	limited := &io.LimitedReader{R: body, N: maxBody + 1}
	reader := bufio.NewReader(limited)
	var parser accountTestSSEFrameParser
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if frame, ready := parser.AddLine(line); ready && strings.TrimSpace(frame.Data) != "[DONE]" {
			consume([]byte(openAICompatPayloadWithEventType(frame.Data, frame.EventType)))
		}
		r.observeNumbers(r.complete)
		if r.stopped {
			return
		}
		if r.text.Len() > 256<<10 {
			r.failure = "output_budget_exceeded"
			return
		}
		if err != nil {
			if err != io.EOF {
				// An explicit upstream cancellation is more precise than a later canceled read.
				if r.failure != "cancelled" || !errors.Is(err, context.Canceled) {
					r.failure = "stream_error"
				}
				r.readError = err
			}
			break
		}
	}
	if frame, ready := parser.Finish(); ready && strings.TrimSpace(frame.Data) != "[DONE]" {
		consume([]byte(openAICompatPayloadWithEventType(frame.Data, frame.EventType)))
	}
	r.observeNumbers(r.complete)
	if r.text.Len() > 256<<10 {
		r.failure = "output_budget_exceeded"
	}
	if limited.N <= 0 {
		r.failure = "response_too_large"
	}
}

type intelligenceResponseResult struct {
	Category, Reason            string
	RequestModel, ResponseModel string
	CheckedAt                   time.Time
	Usage                       IntelligenceUsage
}

func (r *intelligenceResponse) result(_ string) intelligenceResponseResult {
	result := intelligenceResponseResult{CheckedAt: time.Now().UTC(), RequestModel: r.model, ResponseModel: r.responseModel, Usage: r.usage}
	switch {
	case r.failure != "":
		result.Category = r.failure
	case !r.complete:
		result.Category = "missing_terminal"
	case strings.TrimSpace(r.text.String()) == "":
		result.Category = "missing_text"
	default:
		result.Category = "sampled"
	}
	result.Reason = result.Category
	return result
}

// The rule's question is a freshly generated challenge, never a persisted Q&A setting.
func intelligencePayload(model string, rule OpenAIIntelligenceDetectionRule) (map[string]any, error) {
	return map[string]any{"model": model, "stream": true, "store": false, "instructions": "", "input": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": rule.Question}}}}}, nil
}
func intelligenceExcelParentBlockReason(ctx context.Context, gateway *OpenAIGatewayService, parent *Account) string {
	if ctx.Err() != nil {
		return intelligenceContextReason(ctx)
	}
	if !parent.IsCredentialUsableForExcel() {
		return "credentials_unavailable"
	}
	return ""
}

func intelligenceExcelParentAvailable(ctx context.Context, gateway *OpenAIGatewayService, parent *Account) bool {
	return intelligenceExcelParentBlockReason(ctx, gateway, parent) == ""
}

type intelligenceRequestSnapshotKey struct{}

type intelligenceRequestSnapshot struct {
	accountID     int64
	credential    *Account
	siwcAuth      *OpenAISiwcAuthSnapshot
	excelSettings OpenAIExcelSettings
}

func intelligenceCredentialAdmissionReason(target IntelligenceAccountTarget) string {
	credential := target.Account
	if target.request != nil {
		credential = target.request.credential
	}
	if credential == nil {
		return "credentials_unavailable"
	}
	if credential.IsOpenAISiwc() || target.Account.IsOpenAISiwc() {
		if ValidateOpenAISiwcInferenceAccount(credential) != nil {
			return "credentials_unavailable"
		}
		// Expired SIWC credentials are refreshed through the owned-lock snapshot
		// path before model admission and any inference request.
		return ""
	}
	if target.Account != nil && target.Account.IsBasispointsExcelShadow() {
		if !credential.IsCredentialUsableForExcel() {
			return "credentials_unavailable"
		}
		return ""
	}
	if !intelligenceUsesNativeOpenAIProbe(credential) {
		// The shared account tester owns each provider's credential/refresh checks.
		if len(credential.Credentials) == 0 && !credential.IsShadow() {
			return "credentials_unavailable"
		}
		return ""
	}
	if credential.Platform == PlatformOpenAI && credential.Type == AccountTypeAPIKey && !credential.IsShadow() {
		if strings.TrimSpace(credential.GetOpenAIProtocolAPIKey()) == "" {
			return "credentials_unavailable"
		}
	} else if credential.GetOpenAIAccessToken() == "" || credential.IsOpenAITokenExpired() {
		return "credentials_unavailable"
	}
	return ""
}

// Copy JSON configuration recursively so an accepted round owns nested overrides
// as well as its model mapping. Runtime health is checked separately.
func intelligenceSnapshotValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = intelligenceSnapshotValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(value))
		for key, item := range value {
			out[key] = item
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = intelligenceSnapshotValue(item)
		}
		return out
	case []string:
		return append([]string(nil), value...)
	default:
		return value
	}
}

func intelligenceSnapshotAccount(account *Account) *Account {
	if account == nil {
		return nil
	}
	out := *account
	if account.Credentials != nil {
		out.Credentials = intelligenceSnapshotValue(account.Credentials).(map[string]any)
	}
	if account.Extra != nil {
		out.Extra = intelligenceSnapshotValue(account.Extra).(map[string]any)
	}
	out.Proxy = cloneAccountValuePointer(account.Proxy)
	out.ProxyID = cloneAccountValuePointer(account.ProxyID)
	out.ParentAccountID = cloneAccountValuePointer(account.ParentAccountID)
	out.modelMappingCache, out.headerOverrideCache = nil, nil
	out.modelMappingCacheReady, out.headerOverrideCacheReady = false, false
	out.modelMappingCacheShared = false
	if account.excelDefaultModelMapping != nil {
		out.excelDefaultModelMapping = intelligenceSnapshotValue(account.excelDefaultModelMapping).(map[string]string)
	}
	return &out
}

func (s *AccountTestService) intelligenceExcelAdmissionReason(ctx context.Context, account *Account) string {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return ""
	}
	if s == nil || s.accountRepo == nil {
		return "credentials_unavailable"
	}
	current, err := s.accountRepo.GetByID(ctx, account.ID)
	if intelligencePrivateHealthProbe(ctx) && s.rateLimitService != nil && s.rateLimitService.intelligenceService != nil {
		current = s.rateLimitService.intelligenceService.conditionHealthAccount(ctx, current)
	}
	if ctx.Err() != nil {
		return intelligenceContextReason(ctx)
	}
	if err != nil || current == nil || !current.IsBasispointsExcelShadow() ||
		current.ResourceAccountID() != account.ResourceAccountID() {
		return "account_unavailable"
	}
	health := *current
	health.RateLimitResetAt = nil
	if !health.IsSchedulable() {
		return "account_unavailable"
	}
	if intelligencePrivateHealthProbe(ctx) && s.intelligenceAccountRuntimeBlocked(ctx, current, "", false) {
		return "account_unavailable"
	}
	parent, err := resolveCredentialAccount(ctx, s.accountRepo, current)
	if err != nil {
		return "credentials_unavailable"
	}
	if reason := intelligenceExcelParentBlockReason(ctx, s.openaiGatewayService, parent); reason != "" {
		return reason
	}
	if intelligenceAccountRateLimited(ctx, current, "") {
		return "account_rate_limited"
	}
	return ""
}

type intelligenceSampleBudget struct {
	initial, extended time.Duration
}

// Retry-After applies to structured HTTP 529 failures in every trigger mode.
func intelligenceHTTPRetryDelay(value string, retries int, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil && seconds <= uint64((1<<63-1)/int64(time.Second)) {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		if delay := at.Sub(now); delay > 0 {
			return delay
		}
		return 0
	}
	// Saturate exponential backoff instead of overflowing for large configured budgets.
	if retries >= 32 {
		return time.Duration(1<<63 - 1)
	}
	return (2 * time.Second) << retries
}

// The initial timer may be stopped once by real output progress. The hard
// deadline is fixed at sample start and always inherits the parent's deadline.
// CancelCause distinguishes our timeout from caller/event-delivery cancellation.
func intelligenceSampleContext(parent context.Context, budget intelligenceSampleBudget) (context.Context, func(), context.CancelFunc) {
	started := time.Now()
	hardCtx, hardCancel := context.WithDeadline(parent, started.Add(budget.extended))
	ctx, cancel := context.WithCancelCause(hardCtx)
	var mu sync.Mutex
	finished := false
	timer := time.AfterFunc(budget.initial, func() {
		mu.Lock()
		defer mu.Unlock()
		if !finished {
			finished = true
			cancel(context.DeadlineExceeded)
		}
	})
	progress := func() {
		mu.Lock()
		defer mu.Unlock()
		if finished || ctx.Err() != nil {
			return
		}
		finished = true
		timer.Stop()
		if !time.Now().Before(started.Add(budget.initial)) {
			cancel(context.DeadlineExceeded)
		}
	}
	cleanup := func() {
		mu.Lock()
		finished = true
		timer.Stop()
		cancel(context.Canceled)
		mu.Unlock()
		hardCancel()
	}
	return ctx, progress, cleanup
}

func (s *AccountTestService) executeIntelligenceProbe(ctx context.Context, account *Account, model string, rule OpenAIIntelligenceDetectionRule, emit IntelligenceEventSink, guard func(context.Context) error, budget intelligenceSampleBudget, round IntelligenceRound) (result IntelligenceResult) {
	started := time.Now()
	roundID := uuid.NewString()
	trigger, _ := ctx.Value(intelligenceSourceKey{}).(string)
	if trigger == "" {
		trigger = "background"
	}
	var accountID int64
	if account != nil {
		accountID = account.ID
	}
	stats := intelligenceRoundStats{RoundID: roundID}
	reason := ""
	var dispatched, attempts, priced int
	var totalCost float64
	defer func() {
		stats.Samples, stats.Requests = dispatched, attempts
		stats.CheckedAt = time.Now().UTC()
		stats.DurationMS = time.Since(started).Milliseconds()
		if attempts > 0 && attempts == priced && !math.IsNaN(totalCost) && !math.IsInf(totalCost, 0) {
			stats.TotalCost = &totalCost
		}
		result = round.Finish(reason, stats)
		slog.InfoContext(ctx, "intelligence probe round completed", "round_id", roundID, "trigger", trigger, "account_id", accountID, "duration_ms", stats.DurationMS, "reason", reason)
	}()
	// Direct SSE sinks also need serial delivery when the three questions overlap.
	var eventMu sync.Mutex
	var stopSampling context.CancelFunc
	eventDeliveryFailed := false
	notify := func(event string, data any) bool {
		if emit == nil {
			return true
		}
		eventMu.Lock()
		defer eventMu.Unlock()
		if eventDeliveryFailed {
			return false
		}
		if emit(event, data) != nil {
			eventDeliveryFailed = true
			if stopSampling != nil {
				stopSampling()
			}
			return false
		}
		return true
	}
	fail := func(category string) IntelligenceResult {
		if (category == "cancelled" || category == "timeout") && ctx.Err() != nil {
			category = intelligenceContextReason(ctx)
		}
		reason = category
		return IntelligenceResult{}
	}
	if ctx.Err() != nil {
		return fail(intelligenceContextReason(ctx))
	}
	if admission := round.AdmissionReason(); admission != "" {
		return fail(admission)
	}
	if s == nil || s.httpUpstream == nil || account == nil || model == "" {
		return fail("transport_unavailable")
	}
	isSIWC := account.IsOpenAISiwc()
	isAPIKey := account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey && !account.IsShadow()
	genericText := !intelligenceUsesNativeOpenAIProbe(account)
	if account.Platform == "" || account.Type == "" {
		return fail("unsupported_account")
	}
	if genericText {
		if reason := intelligenceCredentialAdmissionReason(IntelligenceAccountTarget{Account: account}); reason != "" {
			return fail(reason)
		}
	}
	if reason := intelligenceTextModelUnsupported(account, rule.Model, model); reason != "" {
		return fail(reason)
	}
	ctx, cancel := context.WithTimeout(ctx, intelligenceRoundTimeout)
	defer cancel()
	if isSIWC {
		proxyCtx, release, err := beginSIWCProxyRequest(ctx, s.proxyResolver, nil, account)
		if err != nil {
			return fail("proxy_unavailable")
		}
		defer release()
		ctx = proxyCtx
	}
	account = intelligenceSnapshotAccount(account)
	credential := account
	var siwcAuth *OpenAISiwcAuthSnapshot
	var excelSettings OpenAIExcelSettings
	if snapshot, _ := ctx.Value(intelligenceRequestSnapshotKey{}).(*intelligenceRequestSnapshot); snapshot != nil && snapshot.accountID == account.ID {
		credential, excelSettings, siwcAuth = snapshot.credential, snapshot.excelSettings, snapshot.siwcAuth
	} else if account.IsBasispointsExcelShadow() {
		parent, err := resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil || parent == nil {
			return fail("credentials_unavailable")
		}
		credential = intelligenceSnapshotAccount(parent)
		account, err = ComposeExcelShadowRuntimeAccount(account, credential)
		if err != nil {
			return fail("credentials_unavailable")
		}
		if s.openaiGatewayService == nil {
			return fail("transport_unavailable")
		}
		excelSettings = s.openaiGatewayService.settingService.GetOpenAIExcelSettings(ctx)
		account = withExcelModelDefaults(account, excelSettings)
	}
	if account.IsBasispointsExcelShadow() {
		if reason := s.intelligenceExcelAdmissionReason(ctx, account); reason != "" {
			return fail(reason)
		}
	}
	// Only the stateless gateway builders are used here. Forwarding policies,
	// client sessions and account-health observers remain in the user path.
	builder := &OpenAIGatewayService{cfg: s.cfg, accountRepo: s.accountRepo}
	var token, endpoint, proxy string
	var err error
	chatCompletions := false
	if !genericText {
		if isSIWC {
			if siwcAuth == nil {
				var actual string
				siwcAuth, actual, _, err = s.prepareSIWCTestAuth(ctx, account, rule.Model)
				if err != nil {
					return fail(intelligenceSIWCAdmissionReason(err))
				}
				if actual != model {
					return fail("configuration_changed")
				}
			} else if _, err := s.revalidateSIWCProbeAccount(ctx, siwcAuth, rule.Model, model); err != nil {
				return fail(intelligenceSIWCAdmissionReason(err))
			}
			credential = intelligenceSnapshotAccount(siwcAuth.Account)
			token, endpoint = siwcAuth.AccessToken, OpenAISiwcResponsesURL
		} else {
			token = credential.GetOpenAIAccessToken()
			if isAPIKey {
				token = strings.TrimSpace(credential.GetOpenAIProtocolAPIKey())
			}
			if account.IsBasispointsExcelShadow() && s.openAITokenProvider != nil {
				var err error
				token, err = s.openAITokenProvider.GetAccessToken(ctx, credential)
				if err != nil {
					return fail("credentials_unavailable")
				}
			}
			if token == "" || (!isAPIKey && !account.IsBasispointsExcelShadow() && credential.IsOpenAITokenExpired()) {
				return fail("credentials_unavailable")
			}
			// OAuth/Web/Login probes retain their established ChatGPT transport.
			// APIKey accounts follow the ordinary gateway's endpoint selection.
			endpoint = chatgptCodexAPIURL
			chatCompletions = isAPIKey && !openai_compat.ShouldUseResponsesAPI(account.Extra)
			if isAPIKey {
				var err error
				if chatCompletions {
					token, endpoint, err = builder.resolveCCFallbackTarget(account)
				} else {
					endpoint, err = builder.openAIResponsesTargetURL(account)
				}
				if err != nil {
					return fail("request_invalid")
				}
			}
		}
		if _, pooled := account.EffectiveProxyPoolConfig(); pooled && !isSIWC {
			_, acquired, release, err := s.proxyResolver.PrepareAccountProxyPoolRequest(ctx, account)
			if release != nil {
				defer release()
			}
			if err != nil || !acquired {
				return fail("proxy_unavailable")
			}
		}
		if account.IsBasispointsExcelShadow() {
			endpoint = basispointsExcelResponsesURL
		}
		if isSIWC {
			proxy, err = resolveSIWCProxyURL(ctx, s.proxyResolver, account, endpoint)
		} else {
			proxy, err = ResolveAccountProxyURL(ctx, s.proxyResolver, account, endpoint)
		}
		if err != nil {
			return fail("proxy_unavailable")
		}
	}
	earlyStopCause := errors.New("intelligence sampling completed")
	samplingCtx, cancelSampling := context.WithCancelCause(ctx)
	samplingCancel := func() { cancelSampling(context.Canceled) }
	stopSampling = samplingCancel
	defer samplingCancel()
	challenges, err := round.Challenges()
	if err != nil || len(challenges) != intelligenceSamples {
		return fail("challenge_error")
	}
	for index, challenge := range challenges {
		if !notify("progress", IntelligenceProgress{Status: "pending", Index: index + 1, Total: intelligenceSamples, Prompt: challenge.Prompt, ExpectedCount: challenge.ExpectedCount}) {
			return fail(intelligenceContextReason(ctx))
		}
	}
	type sampleOutcome struct {
		sample           *IntelligenceSample
		observed         *intelligenceResponse
		usage            IntelligenceUsage
		parameters       map[string]any
		cost             float64
		attempts, priced int
		dispatched       bool
		terminal         bool
		rateLimited      bool
		reason           string
	}
	retryCount := intelligenceDefaultRequestErrorRetryCount
	if rule.samplingConfigResolved {
		retryCount = rule.requestErrorRetryCount
	}
	// Both execution modes share a per-slot physical budget across all retries.
	runSample := func(ctx context.Context, index, total int) (out sampleOutcome) {
		ctx, requestBudget := proberequest.WithBudget(ctx, 1+retryCount)
		defer func() {
			out.attempts = requestBudget.Used()
			out.dispatched = out.attempts > 0
		}()
		challenge := challenges[index]
		account := intelligenceSnapshotAccount(account)
		credential := intelligenceSnapshotAccount(credential)
		sampleStarted := time.Now()
		stop := func(reason string) sampleOutcome {
			out.reason = reason
			return out
		}
		abort := func(reason string) sampleOutcome {
			out.terminal = !(errors.Is(context.Cause(ctx), earlyStopCause) && reason == intelligenceContextReason(ctx))
			return stop(reason)
		}
		defer func() {
			if out.sample == nil {
				return
			}
			if out.observed != nil {
				out.observed.observeNumbers(true)
				out.sample.ReceivedCount = out.observed.receivedCount
				out.observed.logSample(ctx, slog.Default(), roundID, trigger, accountID, index+1, time.Since(sampleStarted), out.reason)
			}
			out.sample.Status, out.sample.Reason = "failed", out.reason
			if out.sample.Valid {
				out.sample.Status = "completed"
			}
			if !notify("sample", out.sample) {
				out.terminal = true
				if out.reason == "" || out.reason == "sampled" || out.reason == "unknown" {
					out.reason = intelligenceContextReason(ctx)
				}
			}
		}()
		if ctx.Err() != nil {
			return abort(intelligenceContextReason(ctx))
		}
		if reason := s.intelligenceExcelAdmissionReason(ctx, account); reason != "" {
			return abort(reason)
		}
		if guard != nil {
			if err := guard(ctx); err != nil {
				return abort(intelligenceErrorReason(err))
			}
		}
		for sameQuestionRetries := 0; ; {
			if ctx.Err() != nil {
				return abort(intelligenceContextReason(ctx))
			}
			observed := &intelligenceResponse{model: model, targetCount: challenge.ExpectedCount, looseMode: rule.looseMode, strictSIWC: isSIWC}
			observed.parseCount = round.Count
			active := &IntelligenceSample{Index: index + 1, Prompt: challenge.Prompt, ExpectedCount: challenge.ExpectedCount}
			out.sample, out.observed = active, observed
			progressEvent := func(delta string) IntelligenceProgress {
				return IntelligenceProgress{Index: index + 1, Total: total, Prompt: challenge.Prompt, Delta: delta, ExpectedCount: challenge.ExpectedCount, ReceivedCount: observed.receivedCount}
			}
			if !notify("progress", progressEvent("")) {
				if sameQuestionRetries == 0 {
					out.sample = nil
				}
				return abort(intelligenceContextReason(ctx))
			}
			sampleCtx, progress, sampleCancel := intelligenceSampleContext(ctx, budget)
			observed.onProgress, observed.cancelTarget = progress, sampleCancel
			deliveryFailed := false
			observed.onCount = func(count int) {
				active.ReceivedCount = count
				if !notify("progress", progressEvent("")) {
					deliveryFailed = true
					sampleCancel()
				}
			}
			if emit != nil {
				observed.onDelta = func(delta string) error {
					if err := sampleCtx.Err(); err != nil {
						return err
					}
					active.Answer += delta
					if !notify("progress", progressEvent(delta)) {
						deliveryFailed = true
						sampleCancel()
						return context.Canceled
					}
					return nil
				}
			}
			var raw []byte
			var request *http.Request
			var err error
			if !genericText {
				payload, _ := intelligencePayload(model, OpenAIIntelligenceDetectionRule{Question: challenge.Prompt})
				raw, _ = json.Marshal(payload)
				if chatCompletions {
					var responsesRequest apicompat.ResponsesRequest
					if err = json.Unmarshal(raw, &responsesRequest); err == nil {
						var chatRequest *apicompat.ChatCompletionsRequest
						chatRequest, err = apicompat.ResponsesToChatCompletionsRequest(&responsesRequest)
						if err == nil {
							chatRequest.StreamOptions = &apicompat.ChatStreamOptions{IncludeUsage: true}
							raw, err = json.Marshal(chatRequest)
						}
					}
				}
				if err == nil {
					raw, err = round.NormalizeRequest(raw)
				}
				if err == nil && isSIWC {
					// The engine may add length/sampling fields. Apply the public
					// SIWC boundary after its final normalization, before recording.
					raw, err = NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
					if err == nil && !intelligenceSIWCRequestValid(raw, model) {
						err = errors.New("SIWC engine produced an invalid final request")
					}
					if err == nil {
						request, err = newSIWCTestRequest(sampleCtx, token, raw, nil)
					}
				} else if err == nil && account.IsBasispointsExcelShadow() {
					raw, err = intelligenceExcelPayload(sampleCtx, account, rule.Model, OpenAIIntelligenceDetectionRule{Question: challenge.Prompt}, excelSettings)
					if err == nil {
						raw, err = round.NormalizeRequest(raw)
					}
					if err == nil {
						request, err = s.openaiGatewayService.buildExcelUpstreamRequest(sampleCtx, account, credential, raw, token)
					}
				} else if err == nil {
					request, err = builder.buildOpenAIAuthenticatedRequest(sampleCtx, account, endpoint, raw, token)
					if err == nil {
						request.Header.Set("Content-Type", "application/json")
						request.Header.Set("Accept", "text/event-stream")
						if customUA := account.GetOpenAIUserAgent(); isAPIKey && customUA != "" {
							request.Header.Set("User-Agent", customUA)
						}
						if !isAPIKey {
							request.Host = "chatgpt.com"
							request.Header.Set("OpenAI-Beta", "responses=experimental")
							enforceCodexIdentityHeadersWithUA(request.Header, account.GetOpenAIUserAgent())
							setOpenAIChatGPTAccountHeaders(request.Header, account)
						}
						account.ApplyHeaderOverrides(request.Context(), request.Header, model)
						if isAPIKey {
							for _, name := range []string{"Host", "ChatGPT-Account-Id", "ChatGPT-User-Id", "X-OpenAI-FedRAMP", "OpenAI-Beta", "Originator"} {
								deleteHeaderAllForms(request.Header, strings.ToLower(name))
							}
						}
					}
				}
				if err != nil {
					sampleCancel()
					if sameQuestionRetries == 0 {
						out.sample = nil
					}
					return stop("request_invalid")
				}
				out.parameters = intelligenceActualRequestParameters(raw)
				for _, name := range []string{openAICodexTurnStateHeader, "cookie", "x-conversation-id", "x-previous-response-id", "session_id", "conversation_id", "x-codex-turn-metadata"} {
					deleteHeaderAllForms(request.Header, name)
				}
				request = request.WithContext(WithHTTPUpstreamRedirectsDisabled(request.Context()))
				if reason := s.intelligenceExcelAdmissionReason(sampleCtx, account); reason != "" {
					if errors.Is(context.Cause(sampleCtx), context.DeadlineExceeded) && ctx.Err() == nil {
						reason = "sample_timeout"
					}
					sampleCancel()
					if sameQuestionRetries == 0 {
						out.sample = nil
					}
					return abort(reason)
				}
			}
			if guard != nil {
				if err := guard(sampleCtx); err != nil {
					sampleCancel()
					if sameQuestionRetries == 0 {
						out.sample = nil
					}
					reason := intelligenceErrorReason(err)
					if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
						reason = "sample_timeout"
					}
					return abort(reason)
				}
			}
			if isSIWC {
				if _, err := s.revalidateSIWCProbeAccount(sampleCtx, siwcAuth, rule.Model, model); err != nil {
					sampleCancel()
					if sameQuestionRetries == 0 {
						out.sample = nil
					}
					return abort(intelligenceSIWCAdmissionReason(err))
				}
			}
			accumulateUsage := func() {
				if !genericText {
					if cost := s.intelligenceSampleCost(ctx, account, credential, raw, observed); cost != nil {
						out.cost += *cost
						out.priced++
					}
				}
				out.usage.InputTokens += observed.usage.InputTokens
				out.usage.OutputTokens += observed.usage.OutputTokens
				out.usage.TotalTokens += observed.usage.TotalTokens
			}
			if genericText {
				s.sampleIntelligenceAccountText(sampleCtx, account, rule.Model, challenge.Prompt, observed)
			} else {
				var response *http.Response
				var requestErr error
				if account.IsBasispointsExcelShadow() {
					response, requestErr = s.httpUpstream.Do(request, proxy, credential.ID, credential.Concurrency)
				} else {
					response, requestErr = s.httpUpstream.DoWithTLS(request, proxy, credential.ID, credential.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
				}
				if requestErr != nil {
					timedOut := errors.Is(context.Cause(sampleCtx), context.DeadlineExceeded) || errors.Is(requestErr, context.DeadlineExceeded)
					sampleCancel()
					if ctx.Err() != nil {
						return abort(intelligenceContextReason(ctx))
					}
					if timedOut {
						return stop("sample_timeout")
					}
					if errors.Is(requestErr, context.Canceled) {
						return stop("request_cancelled")
					}
					return stop("network_error")
				}
				if response == nil || response.Body == nil {
					sampleCancel()
					return stop("invalid_response")
				}
				observed.httpStatus, observed.retryAfter = response.StatusCode, response.Header.Get("Retry-After")
				if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
					observed.failure = intelligenceHTTPFailureReason(response.StatusCode)
					body, readErr := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
					response.Body.Close()
					if readErr == nil && len(body) <= 4<<20 {
						observed.onDelta, observed.onCount = nil, nil
						if chatCompletions {
							if gjson.ValidBytes(body) {
								observed.consumeChatErrorUsage(body)
							} else {
								observed.readFrames(bytes.NewReader(body), observed.consumeChatErrorUsage)
							}
						} else if gjson.ValidBytes(body) {
							observed.consumeUsage(gjson.Parse(openAICompatPayloadWithEventType(string(body), "error")))
						} else {
							observed.read(bytes.NewReader(body))
						}
					}
				} else {
					if isSIWC {
						observed.readSIWC(sampleCtx, response)
					} else if chatCompletions {
						observed.readChatCompletions(response.Body)
					} else {
						observed.read(response.Body)
					}
					response.Body.Close()
				}
			}
			timedOut := sampleCtx.Err() != nil
			sampleCancel()
			observed.observeNumbers(true)
			if observed.complete && observed.text.Len() > 0 && observed.text.Len() <= 256<<10 {
				active.Answer = observed.text.String()
			}
			accumulateUsage()
			out.rateLimited = observed.httpStatus == http.StatusTooManyRequests
			if deliveryFailed {
				return abort(intelligenceContextReason(ctx))
			}
			if observed.httpStatus < http.StatusOK || observed.httpStatus >= http.StatusMultipleChoices {
				if observed.httpStatus > 0 {
					failure := intelligenceHTTPFailureReason(observed.httpStatus)
					if observed.httpStatus == http.StatusTooManyRequests {
						if ctx.Err() != nil && !errors.Is(context.Cause(ctx), earlyStopCause) {
							return abort(intelligenceContextReason(ctx))
						}
						return abort("account_rate_limited")
					}
					if observed.httpStatus != 529 {
						if ctx.Err() != nil {
							return abort(failure)
						}
						return stop(failure)
					}
					if ctx.Err() != nil {
						return abort(intelligenceContextReason(ctx))
					}
					if sameQuestionRetries >= retryCount || requestBudget.Remaining() == 0 {
						return stop(failure + "_retry_exhausted")
					}
					delay := intelligenceHTTPRetryDelay(observed.retryAfter, sameQuestionRetries, time.Now())
					if deadline, ok := ctx.Deadline(); ok && delay >= time.Until(deadline) {
						return abort("timeout")
					}
					timer := time.NewTimer(delay)
					select {
					case <-ctx.Done():
						timer.Stop()
						return abort(intelligenceContextReason(ctx))
					case <-timer.C:
					}
					sameQuestionRetries++
					continue
				}
			}
			if attempt := observed.result(""); attempt.Category != "sampled" {
				if timedOut {
					if ctx.Err() != nil {
						return abort(intelligenceContextReason(ctx))
					}
					return stop("sample_timeout")
				}
				if attempt.Category == "cancelled" {
					if ctx.Err() != nil {
						return abort(intelligenceContextReason(ctx))
					}
					return stop("upstream_cancelled")
				}
				if attempt.Category == "stream_error" && errors.Is(observed.readError, context.Canceled) {
					if ctx.Err() != nil {
						return abort(intelligenceContextReason(ctx))
					}
					return stop("request_cancelled")
				}
				return stop(attempt.Category)
			}
			active.Valid = round.Valid(challenge, observed.text.String())
			if !active.Valid {
				return stop("invalid_sample")
			}
			return stop("sampled")
		}
	}

	samplingFailures, validSamples := 0, 0
	lastSamplingFailure := ""
	limitStopped := false
	finishGuard := func(category string) IntelligenceResult {
		if limitStopped && validSamples == 0 && ctx.Err() == nil && !eventDeliveryFailed {
			slog.InfoContext(ctx, "intelligence probe rate-limit discard guarded", "round_id", roundID, "account_id", accountID, "guard_reason", category)
			return fail("account_rate_limited")
		}
		return fail(category)
	}
	accountOutcome := func(out sampleOutcome) {
		if out.dispatched {
			dispatched++
		}
		attempts += out.attempts
		priced += out.priced
		totalCost += out.cost
		stats.Usage.InputTokens += out.usage.InputTokens
		stats.Usage.OutputTokens += out.usage.OutputTokens
		stats.Usage.TotalTokens += out.usage.TotalTokens
	}
	recordFailure := func(out sampleOutcome) {
		if out.reason != "" && out.reason != "sampled" {
			samplingFailures++
			if lastSamplingFailure == "" {
				lastSamplingFailure = out.reason
			}
		}
	}
	accept := func(index int, out sampleOutcome) {
		limitStopped = limitStopped || out.rateLimited || out.reason == "account_rate_limited"
		if out.observed != nil && out.sample != nil && out.sample.Valid {
			stats.ResponseModel = out.observed.responseModel
		}
		if out.sample != nil && out.dispatched {
			targetStopped := out.observed != nil && out.observed.targetStopped
			round.Accept(intelligenceAcceptedSample{Index: index, Requests: out.attempts, Challenge: challenges[index], Sample: out.sample, TargetStopped: targetStopped, Parameters: out.parameters})
			if out.sample.Valid {
				validSamples++
			}
		}
		recordFailure(out)
	}
	if rule.parallelRequests {
		type completion struct {
			index int
			out   sampleOutcome
		}
		completed := make(chan completion, intelligenceSamples)
		for index := 0; index < intelligenceSamples; index++ {
			go func(index int) {
				completed <- completion{index, runSample(samplingCtx, index, intelligenceSamples)}
			}(index)
		}
		accepting := true
		terminalReason := ""
		for received := 0; received < intelligenceSamples; received++ {
			item := <-completed
			accountOutcome(item.out)
			if !accepting {
				if item.out.terminal && terminalReason == "" {
					terminalReason = item.out.reason
				} else if item.out.reason != intelligenceContextReason(samplingCtx) {
					// Preserve a real late failure without adding its output to the frozen analysis.
					recordFailure(item.out)
				}
				continue
			}
			accept(item.index, item.out)
			if item.out.terminal {
				terminalReason = item.out.reason
				accepting = false
				samplingCancel()
				continue
			}
			if item.out.sample != nil && item.out.sample.Valid && !round.Continue(received+1, samplingFailures) {
				// The accepted outputs now own the conclusion; later workers only add accounting.
				accepting = false
				cancelSampling(earlyStopCause)
			}
		}
		if terminalReason != "" {
			if terminalReason != "account_rate_limited" {
				return finishGuard(terminalReason)
			}
			limitStopped = true
		}
	} else {
		for index := 0; index < intelligenceSamples; index++ {
			out := runSample(samplingCtx, index, intelligenceSamples)
			accountOutcome(out)
			accept(index, out)
			if out.terminal {
				if out.reason != "account_rate_limited" {
					return finishGuard(out.reason)
				}
				limitStopped = true
				break
			}
			if out.sample != nil && out.sample.Valid && !round.Continue(index+1, samplingFailures) {
				break
			}
		}
	}
	if ctx.Err() != nil {
		return fail(intelligenceContextReason(ctx))
	}
	if eventDeliveryFailed {
		return fail(intelligenceContextReason(ctx))
	}
	if isSIWC {
		if _, err := s.revalidateSIWCProbeAccount(ctx, siwcAuth, rule.Model, model); err != nil {
			return finishGuard(intelligenceSIWCAdmissionReason(err))
		}
	}
	if reason := s.intelligenceExcelAdmissionReason(ctx, account); reason != "" {
		return finishGuard(reason)
	}
	if guard != nil {
		if err := guard(ctx); err != nil {
			return finishGuard(intelligenceErrorReason(err))
		}
	}
	if limitStopped {
		return fail("account_rate_limited")
	}
	if lastSamplingFailure != "" {
		return fail(lastSamplingFailure)
	}
	return IntelligenceResult{}
}
