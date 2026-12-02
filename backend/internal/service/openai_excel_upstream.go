package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/tidwall/gjson"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
)

const basispointsExcelResponsesURL = "https://bps.openai.com/basispoints/api/responses"
const excelResponsesEndpoint = "/basispoints/api/responses"

// Preserve exact numbers in schemas and historical tool inputs across rewrites.
// A second value is rejected just as json.Unmarshal rejects trailing JSON.
func decodeExcelRequestJSON(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("Excel request must contain a single JSON value")
	}
	return nil
}

// excelUnsupportedRequestFields are Responses fields this upstream cannot carry.
// They are removed from the forwarded body rather than refused; see the drop loop
// in normalizeExcelResponsesBody for what each omission costs the client.
var excelUnsupportedRequestFields = []string{"previous_response_id", "conversation", "background", "tool_choice"}

// Only truncation with a known token limit is representable as length/max_tokens.
// Other incomplete or cancelled responses must not become a successful stop.
func excelCompatTerminalAccepted(response *apicompat.ResponsesResponse) bool {
	return response != nil && (response.Status == "completed" ||
		(response.Status == "incomplete" && response.IncompleteDetails != nil && response.IncompleteDetails.Reason == "max_output_tokens"))
}

func excelCompatEventFailed(event *apicompat.ResponsesStreamEvent) bool {
	switch event.Type {
	case "error", "response.failed", "response.cancelled":
		return true
	case "response.incomplete", "response.completed":
		return !excelCompatTerminalAccepted(event.Response)
	}
	return false
}

// validateExcelCompatTools runs on the raw request: typed converters cannot
// preserve custom tool definitions/calls. Responses remains lossless for them.
func validateExcelCompatTools(body []byte) error {
	for _, tool := range gjson.GetBytes(body, "tools").Array() {
		if tool.Get("type").String() == "custom" {
			return fmt.Errorf("Excel custom tools require the Responses API")
		}
	}
	for _, message := range gjson.GetBytes(body, "messages").Array() {
		for _, call := range message.Get("tool_calls").Array() {
			if call.Get("type").String() == "custom" || call.Get("custom").Exists() {
				return fmt.Errorf("Excel custom tool calls require the Responses API")
			}
		}
	}
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if typ := item.Get("type").String(); typ == "custom_tool_call" || typ == "custom_tool_call_output" {
			return fmt.Errorf("Excel custom tool calls require the Responses API")
		}
	}
	return nil
}

// Validate the caller's history before shared compatibility converters can
// replace missing arguments with {} or empty tool results with placeholder text.
// Overrides only restore genuinely supplied empty values after typed marshaling.
type excelCompatHistoryOverrides struct {
	empty  map[string]any
	errors map[string]any
}

func excelValidateCompatHistory(raw map[string]any, ingress string, evidence excelDashboardEvidence) (*excelCompatHistoryOverrides, error) {
	emptyOutputs := &excelCompatHistoryOverrides{empty: map[string]any{}, errors: map[string]any{}}
	if ingress != "chat" && ingress != "messages" {
		return emptyOutputs, nil
	}
	outputs := map[string]any{}
	validID := func(value any) bool {
		text, ok := value.(string)
		return ok && text != "" && strings.TrimSpace(text) == text
	}
	call := func(id, name, payload any, encoded bool) error {
		if !validID(id) || !validID(name) {
			return fmt.Errorf("invalid Excel compatibility tool history identity")
		}
		if encoded {
			text, ok := payload.(string)
			tool, _ := name.(string)
			callID, _ := id.(string)
			diagnostic := evidence
			diagnostic.name, diagnostic.callID = tool, callID
			if !ok || text == "" || diagnostic.decodeTool("compat_history_json", "/arguments", []byte(text), &payload) != nil {
				return fmt.Errorf("invalid Excel compatibility tool history arguments")
			}
		}
		if object, ok := payload.(map[string]any); !ok || object == nil {
			return fmt.Errorf("invalid Excel compatibility tool history arguments")
		}
		return nil
	}
	result := func(id, content any, isError bool) error {
		if !validID(id) {
			return fmt.Errorf("invalid Excel compatibility tool result identity")
		}
		empty := false
		switch value := content.(type) {
		case string:
			empty = value == ""
		case []any:
			empty = len(value) == 0
			for _, part := range value {
				if _, ok := part.(map[string]any); !ok {
					return fmt.Errorf("invalid Excel compatibility tool result content")
				}
			}
		default:
			return fmt.Errorf("invalid Excel compatibility tool result content")
		}
		key := id.(string)
		signature := map[string]any{"content": content, "is_error": isError}
		if previous, exists := outputs[key]; exists && !excelJSONEqual(previous, signature) {
			return fmt.Errorf("Excel conflicting duplicate tool result")
		}
		outputs[key] = signature
		if empty {
			emptyOutputs.empty[key] = content
		}
		if isError {
			emptyOutputs.errors[key] = content
		}
		return nil
	}
	messages, _ := raw["messages"].([]any)
	for _, value := range messages {
		message, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if ingress == "chat" {
			calls, _ := message["tool_calls"].([]any)
			for _, value := range calls {
				tool, ok := value.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("invalid Excel compatibility tool history")
				}
				function, _ := tool["function"].(map[string]any)
				if err := call(tool["id"], function["name"], function["arguments"], true); err != nil {
					return nil, err
				}
			}
			if message["role"] == "tool" {
				if err := result(message["tool_call_id"], message["content"], false); err != nil {
					return nil, err
				}
			}
		} else {
			blocks, _ := message["content"].([]any)
			for _, value := range blocks {
				block, ok := value.(map[string]any)
				if !ok {
					continue
				}
				switch block["type"] {
				case "tool_use":
					if err := call(block["id"], block["name"], block["input"], false); err != nil {
						return nil, err
					}
				case "tool_result":
					content, exists := block["content"]
					// Messages permits an omitted tool_result content; the result
					// item itself is present. This is distinct from absent tool_use input.
					if !exists {
						content = ""
					}
					if err := result(block["tool_use_id"], content, block["is_error"] == true); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return emptyOutputs, nil
}

func excelRestoreCompatEmptyOutputs(raw map[string]any, emptyOutputs *excelCompatHistoryOverrides) {
	items, _ := raw["input"].([]any)
	for _, value := range items {
		item, ok := value.(map[string]any)
		if !ok || item["type"] != "function_call_output" {
			continue
		}
		id, _ := item["call_id"].(string)
		if output, exists := emptyOutputs.empty[id]; exists {
			item["output"] = output
		}
		if original, failed := emptyOutputs.errors[id]; failed {
			item["_excel_tool_result_error"] = true
			if text, ok := original.(string); ok {
				item["output"] = text
			}
		}
	}
}

func excelResponseErrorCode(response *apicompat.ResponsesResponse) string {
	if response != nil && response.Error != nil {
		return response.Error.Code
	}
	return ""
}

func excelBlankErrorCode(err error) string {
	if err != nil && strings.Contains(err.Error(), "upstream_blank_delta_limit") {
		return "upstream_blank_delta_limit"
	}
	return ""
}

func writeExcelCompatTerminalError(c *gin.Context, ingress, terminal string, codes ...string) error {
	message := "The upstream service could not complete the request."
	if response := excelTextFailureResponse(c); response != nil {
		detail := excelSafeErrorDetail(response)
		if len(detail) > 0 {
			kind, _ := detail["type"].(string)
			if kind == "" {
				kind = "upstream_error"
			}
			if text, ok := detail["message"].(string); ok {
				message = text
			}
			if retryable, known := excelResponseRetryable(response); known {
				detail["retryable"] = retryable
			}
			if err := writeExcelHTTPError(c, ingress, http.StatusBadGateway, kind, message, gin.H(detail)); err != nil {
				return err
			}
			return fmt.Errorf("%s", message)
		}
	}
	MarkResponseCommitted(c)
	if c.Writer.Written() {
		payload := gin.H{"error": gin.H{"type": "upstream_error", "message": message}}
		if !excelTextRequest(c) && excelRetryExhausted(c) {
			payload["retryable"] = true
		}
		if ingress == "messages" {
			payload["type"] = "error"
		}
		data, _ := json.Marshal(payload)
		if ingress == "messages" {
			_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", data)
		} else {
			_, _ = fmt.Fprintf(c.Writer, "data: %s\n\ndata: [DONE]\n\n", data)
		}
		c.Writer.Flush()
	} else if !excelTextRequest(c) && excelRetryExhausted(c) {
		if err := writeExcelHTTPError(c, ingress, http.StatusBadGateway, "upstream_error", message, nil); err != nil {
			return err
		}
	} else if ingress == "messages" {
		writeAnthropicError(c, http.StatusBadGateway, "upstream_error", message)
	} else {
		writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", message)
	}
	return fmt.Errorf("%s", message)
}

func applyExcelProductHeaders(headers http.Header, credentialAccount *Account) {
	for k, v := range map[string]string{
		"X-Basispoints-Auth-Mode":                             "chatgpt",
		"X-OpenAI-Internal-Basispoints-Client-Agent-Profile":  "excel",
		"X-OpenAI-Internal-Basispoints-Client-Editor":         "excel",
		"X-OpenAI-Internal-Basispoints-Client-Host":           "office",
		"X-OpenAI-Internal-Basispoints-Client-Platform":       "excel",
		"X-OpenAI-Internal-Basispoints-Client-Platform-Class": "PC",
		"X-OpenAI-Internal-Basispoints-Client-Product":        "basispoints-excel-plugin",
		"X-OpenAI-Internal-Basispoints-Client-Runtime":        "desktop",
		"X-OpenAI-Internal-Basispoints-Office-Host":           "Excel",
		"X-OpenAI-Internal-Basispoints-Office-Platform":       "PC",
		"X-Stainless-Arch":                                    "unknown", "X-Stainless-Lang": "js", "X-Stainless-Os": "Unknown",
		"X-Stainless-Package-Version": "6.31.0", "X-Stainless-Retry-Count": "0", "X-Stainless-Runtime": "browser:chrome",
		"Origin": "https://bps.openai.com", "Accept-Encoding": "identity", "Accept": "text/event-stream", "Content-Type": "application/json",
	} {
		headers.Set(k, v)
	}
	if credentialAccount != nil {
		id := credentialAccount.GetCredential("chatgpt_account_id")
		headers.Set("ChatGPT-Account-ID", id)
		headers.Set("X-OpenAI-Account-ID", id)
	}
}

// Operational overrides may customize product headers but cannot change the
// parent credential or reintroduce Codex session/State identities.
func pinExcelCredentialHeaders(headers http.Header, parent *Account, authorization string) {
	headers.Set("Authorization", authorization)
	id := parent.GetCredential("chatgpt_account_id")
	headers.Set("ChatGPT-Account-ID", id)
	headers.Set("X-OpenAI-Account-ID", id)
	for _, key := range []string{"X-Codex-Turn-State", "OpenAI-Beta", "Originator", "Session-Id", "Session_Id", "Conversation-Id", "Conversation_Id", "X-Codex-Beta-Features"} {
		headers.Del(key)
	}
}

type excelIdentity struct{ UserID, APIKeyID int64 }
type excelIdentityContextKey struct{}
type excelToolGuidanceChoiceContextKey struct{}

// Preserve only the original dictionary's prompt semantics across unsupported
// field removal and compatibility conversion; it never changes tool authority.
func withExcelToolGuidanceChoice(ctx context.Context, raw map[string]any) context.Context {
	if _, captured := ctx.Value(excelToolGuidanceChoiceContextKey{}).(map[string]any); captured {
		return ctx
	}
	if choice, ok := raw["tool_choice"].(map[string]any); ok {
		return context.WithValue(ctx, excelToolGuidanceChoiceContextKey{}, cloneExcelObject(choice))
	}
	return ctx
}

func withExcelIdentity(ctx context.Context, c *gin.Context) context.Context {
	identity := excelIdentity{}
	if c != nil {
		if v, ok := c.Get("api_key"); ok {
			if key, ok := v.(*APIKey); ok && key != nil {
				identity.APIKeyID = key.ID
				identity.UserID = key.UserID
			}
		}
	}
	return context.WithValue(ctx, excelIdentityContextKey{}, identity)
}
func excelDigest(value any) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:])
}
func excelInputItems(input any) ([]any, error) {
	if text, ok := input.(string); ok {
		return []any{map[string]any{"type": "message", "role": "user", "content": text}}, nil
	}
	if input == nil {
		return []any{}, nil
	}
	items, ok := input.([]any)
	if !ok {
		return nil, fmt.Errorf("Excel input must be a string or array")
	}
	return items, nil
}
func canonicalExcelRootItem(raw map[string]any) map[string]any {
	root := cloneExcelObject(raw)
	if root == nil {
		return nil
	}
	delete(root, "internal_chat_message_metadata_passthrough")
	if root["role"] == "user" && (root["type"] == nil || root["type"] == "message") {
		root["type"] = "message"
		if text, ok := root["content"].(string); ok {
			root["content"] = []any{map[string]any{"type": "input_text", "text": text}}
		}
	}
	return root
}

func excelSessionScope(ctx context.Context, account *Account, body map[string]any, identityInput any) (string, string, int, error) {
	items, err := excelInputItems(identityInput)
	if err != nil {
		return "", "", 0, err
	}
	identity, _ := ctx.Value(excelIdentityContextKey{}).(excelIdentity)
	var root any
	lastUser := -1
	iteration := 1
	for i, raw := range items {
		if item, ok := raw.(map[string]any); ok && item["role"] == "user" {
			if root == nil {
				root = canonicalExcelRootItem(item)
			}
			lastUser = i
			iteration = 1
		} else if ok && (item["type"] == "function_call_output" || item["type"] == "custom_tool_call_output") {
			iteration++
		}
	}
	task := excelDigest([]any{identity.UserID, identity.APIKeyID, account.ResourceAccountID(), "excel", body["prompt_cache_key"], root})
	turnItems := items
	if lastUser >= 0 {
		turnItems = items[:lastUser+1]
	}
	cleanTurn := make([]any, 0, len(turnItems))
	for _, value := range turnItems {
		if item, ok := value.(map[string]any); ok {
			item = cloneExcelObject(item)
			delete(item, "internal_chat_message_metadata_passthrough")
			cleanTurn = append(cleanTurn, item)
		} else {
			cleanTurn = append(cleanTurn, value)
		}
	}
	return task, excelDigest([]any{task, cleanTurn}), iteration, nil
}

// normalizeExcelOutputFormats strips every output-format declaration, because
// this upstream carries only ordinary text.
//
// A json_object / json_schema declaration is therefore DEGRADED, not honored:
// the operator explicitly asked for unsupported parameters to be dropped rather
// than rejected. The consequence is real and client-visible — a caller that
// requested a JSON schema may receive output that is not valid JSON and does not
// follow the schema at all, because nothing downstream constrains the model.
// The schema is deliberately NOT injected into the prompt: pretending to support
// strict structured output would be worse than an observable degradation.
// Every drop is logged and surfaced through the response-header marker.
//
// The original request is normalized too, before typed compatibility conversion
// can silently discard a declaration it does not recognize.
func normalizeExcelOutputFormats(ctx context.Context, account *Account, raw map[string]any) {
	strip := func(container map[string]any, key, path string) {
		value, exists := container[key]
		if !exists || value == nil {
			return
		}
		if format, ok := value.(map[string]any); ok && format["type"] == "text" && len(format) == 1 {
			delete(container, key)
			return
		}
		recordExcelDegradation(ctx, account, container, key, path)
	}
	for _, key := range []string{"response_format", "output_format"} {
		strip(raw, key, key)
	}
	for _, key := range []string{"text", "output_config"} {
		value, exists := raw[key]
		if !exists || value == nil {
			continue
		}
		container, ok := value.(map[string]any)
		if !ok {
			recordExcelDegradation(ctx, account, raw, key, key)
			continue
		}
		strip(container, "format", key+".format")
		if len(container) == 0 {
			delete(raw, key)
		}
	}
}

// excelDeliveryWriter observes write errors even when a compatibility handler
// drains the upstream after a disconnect. FlushError exposes the downstream
// result while the existing write accounting remains unchanged.
type excelDeliveryWriter struct {
	gin.ResponseWriter
	err error
}

func (w *excelDeliveryWriter) FlushObserved() error {
	return httputil.FlushResponseWriter(w.ResponseWriter)
}

func (w *excelDeliveryWriter) FlushError() error {
	err := w.FlushObserved()
	if err == httputil.ErrFlushUnobserved {
		return nil
	}
	return err
}

func (w *excelDeliveryWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if w.err == nil {
		w.err = err
	}
	return n, err
}

func (w *excelDeliveryWriter) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	if err == nil && n != len(s) {
		err = io.ErrShortWrite
	}
	if w.err == nil {
		w.err = err
	}
	return n, err
}

func normalizeExcelResponsesBody(ctx context.Context, account *Account, body []byte, identityInput any, stream bool, snapshots ...OpenAIExcelSettings) ([]byte, error) {
	evidence := excelDashboardObserve(ctx)
	var raw map[string]any
	if err := evidence.decodeRequest("request_json", body, &raw); err != nil || raw == nil {
		if err == nil {
			evidence.report("request_json", "", body, fmt.Errorf("expected a JSON object"))
		}
		return nil, fmt.Errorf("invalid Excel Responses request")
	}
	prepared, err := prepareExcelToolsObserved(raw, evidence)
	if err != nil {
		return nil, err
	}
	return normalizeExcelResponsesBodyPrepared(ctx, account, body, identityInput, stream, prepared, snapshots...)
}

func normalizeExcelResponsesBodyPrepared(ctx context.Context, account *Account, body []byte, identityInput any, stream bool, prepared *excelPreparedTools, snapshots ...OpenAIExcelSettings) ([]byte, error) {
	if prepared.normalizedDigest != ([32]byte{}) && sha256.Sum256(body) == prepared.normalizedDigest {
		return append([]byte(nil), body...), nil
	}
	if len(snapshots) > 0 {
		account = withExcelModelDefaults(account, snapshots[0])
	}
	evidence := excelDashboardObserve(ctx)
	var raw map[string]any
	if err := evidence.decodeRequest("normalize_json", body, &raw); err != nil || raw == nil {
		if err == nil {
			evidence.report("normalize_json", "", body, fmt.Errorf("expected a JSON object"))
		}
		return nil, fmt.Errorf("invalid Excel Responses request")
	}
	filter := DefaultOpenAIExcelToolFilterConfig()
	if len(snapshots) > 0 {
		filter = snapshots[0].ToolFilter.Clone()
	}
	if err := prepared.freezePolicy(raw, filter); err != nil {
		return nil, err
	}
	prepared.options.redaction = excelErrorRedactorFromContext(ctx)
	toolsDisabled := prepared.options.toolsDisabled
	ctx = withExcelToolGuidanceChoice(ctx, raw)
	normalizeExcelOutputFormats(ctx, account, raw)
	// Client tool controls are enforced at the delivery boundary. Other fields
	// without an Excel representation retain their existing degradation marker.
	for _, key := range excelUnsupportedRequestFields {
		value, exists := raw[key]
		if !exists || value == nil {
			continue
		}
		if key == "tool_choice" {
			delete(raw, key)
			continue
		}
		recordExcelDegradation(ctx, account, raw, key, key)
	}
	// include and reasoning.summary have no Excel representation, and store is
	// forced off below because this upstream keeps no client-visible state.
	// Dropping them lets a native-Responses-semantics request be served here
	// instead of refused, at the cost of the extra output it asked for.
	if value, exists := raw["include"]; exists && value != nil {
		recordExcelDegradation(ctx, account, raw, "include", "include")
	}
	if store, ok := raw["store"].(bool); ok && store {
		// store is overwritten to false below; record the loss of the promise.
		recordExcelDegradation(ctx, account, nil, "", "store")
	}
	if reasoning, ok := raw["reasoning"].(map[string]any); ok {
		if summary, exists := reasoning["summary"]; exists && summary != nil {
			recordExcelDegradation(ctx, account, reasoning, "summary", "reasoning.summary")
		}
	}
	model, _ := raw["model"].(string)
	upstream, err := resolveExcelUpstreamModel(account, model)
	if err != nil {
		return nil, err
	}
	raw["model"] = upstream
	config := DefaultOpenAIExcelToolTransportConfig()
	fields := DefaultOpenAIExcelJSONRawFieldsConfig()
	if len(snapshots) > 0 {
		config = snapshots[0].ToolTransport
		fields = snapshots[0].JSONRawFields
	}
	if err := prepared.selectProtocol(config, upstream, fields); err != nil {
		return nil, err
	}
	if identityInput == nil {
		identityInput = raw["input"]
	}
	scope, turn, iteration, err := excelSessionScope(ctx, account, raw, identityInput)
	if err != nil {
		return nil, err
	}
	// Preparation already selected and validated directory carriers. Strip
	// those transport-only items without rebuilding its catalog or schemas.
	if items, ok := raw["input"].([]any); ok {
		input := make([]any, 0, len(items))
		for _, value := range items {
			item, _ := value.(map[string]any)
			if item["type"] != "additional_tools" && item["type"] != "tool_search_output" {
				input = append(input, value)
			}
		}
		raw["input"] = input
	}
	raw["tools"] = cloneExcelTools(prepared.declarations)
	input, err := excelInputItems(raw["input"])
	if err != nil {
		return nil, err
	}
	input, err = replayExcelInputPrepared(input, scope, prepared, prepared.catalog)
	if err != nil {
		evidence.report("tool_history", "/input", raw["input"], err)
		return nil, err
	}
	instructions, _ := raw["instructions"].(string)
	degradeExcelUnsupportedTools(ctx, account, raw)
	promptPrepared := prepared
	if toolsDisabled {
		delete(raw, "tools")
		copy := *prepared
		copy.tools, copy.catalog = nil, nil
		promptPrepared = &copy
	}
	choice, _ := ctx.Value(excelToolGuidanceChoiceContextKey{}).(map[string]any)
	catalog, err := excelToolInstructionsPrepared(promptPrepared, raw["tools"], choice, excelAllowsMultipleToolCalls(raw))
	if err != nil {
		return nil, err
	}
	if toolsDisabled {
		catalog += " This request sets tool_choice:none. Do not invoke any tools, including native web search."
	}
	prologue := []any{}
	developer := func(text string) map[string]any {
		return map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": text}}}
	}
	prologue = append(prologue, developer(catalog))
	reminder, err := excelToolProtocolReminderPrepared(promptPrepared, excelAllowsMultipleToolCalls(raw))
	if err != nil {
		return nil, err
	}
	if reminder != "" {
		prologue = append(prologue, developer(reminder))
	}
	if strings.TrimSpace(instructions) != "" {
		prologue = append(prologue, developer(instructions))
	}
	input = append(prologue, input...)
	runtime := excelToolRuntimeInstructions(promptPrepared)
	if runtime != "" {
		input = append(input, developer(runtime))
	}
	prepared.dashboardPrompt = excelDashboardToolPrompt(ctx, promptPrepared, catalog, reminder, runtime)
	raw["input"] = input
	delete(raw, "instructions")
	delete(raw, "tools")
	effort, _ := raw["reasoning_effort"].(string)
	switch v := raw["reasoning"].(type) {
	case string:
		effort = v
	case map[string]any:
		effort, _ = v["effort"].(string)
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "x-high", "extra-high", "extra_high":
		effort = "xhigh"
	case "low", "medium", "high", "xhigh":
	default:
		effort = "medium"
	}
	delete(raw, "reasoning")
	raw["reasoning_effort"] = effort
	raw["model_selection"] = "explicit"
	raw["store"] = false
	raw["stream"] = true
	if _, valid := raw["context_management"].([]any); !valid {
		threshold := defaultOpenAIExcelSettings().ContextCompactThreshold
		if len(snapshots) > 0 && snapshots[0].ContextCompactThreshold > 0 {
			threshold = snapshots[0].ContextCompactThreshold
		}
		raw["context_management"] = []any{map[string]any{"type": "compaction", "compact_threshold": threshold}}
	}
	metadata := map[string]any{}
	if supplied, ok := raw["metadata"].(map[string]any); ok {
		keys := make([]string, 0, len(supplied))
		for key := range supplied {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			// Session/auth identity and tools-version provenance are server-owned.
			if strings.HasPrefix(key, "bps_") || strings.Contains(key, "tools_version") || key == "user_id" || key == "api_key_id" || key == "resource_id" {
				continue
			}
			var text string
			switch value := supplied[key].(type) {
			case string:
				text = value
			case json.Number:
				text = value.String()
			case bool:
				if value {
					text = "True"
				} else {
					text = "False"
				}
			default:
				continue
			}
			k, v := []rune(key), []rune(text)
			if len(k) > 64 {
				k = k[:64]
			}
			if len(v) > 512 {
				v = v[:512]
			}
			metadata[string(k)] = string(v)
		}
	}
	metadata["task_id"] = "task_" + scope
	metadata["turn_id"] = "turn_" + turn
	metadata["agent_iteration"] = strconv.Itoa(iteration)
	raw["metadata"] = metadata
	// Construct, rather than prune, the complete public-to-Excel field whitelist.
	output := map[string]any{}
	for _, key := range []string{"model", "model_selection", "stream", "store", "input", "reasoning_effort", "context_management", "metadata"} {
		output[key] = raw[key]
	}
	if key, ok := raw["prompt_cache_key"].(string); ok && strings.TrimSpace(key) != "" {
		output["prompt_cache_key"] = key
	}
	encoded, err := json.Marshal(output)
	if err == nil {
		prepared.normalizedDigest = sha256.Sum256(encoded)
	}
	return encoded, err
}

func (s *OpenAIGatewayService) excelPictureProcessor() *excelPictures {
	s.excelPicturesOnce.Do(func() {
		cfg := config.DefaultExcelConfig()
		if s.cfg != nil && s.cfg.Excel.MaxImageBytes > 0 {
			cfg = s.cfg.Excel
		}
		s.excelPictures = newExcelPictures(cfg)
	})
	return s.excelPictures
}

// excelWithoutEncryptedReasoning preserves all explicit history except ciphertext.
// Copy on change keeps the caller's request and its original identity input intact.
func excelWithoutEncryptedReasoning(body map[string]any) (map[string]any, bool) {
	items, ok := body["input"].([]any)
	if !ok {
		return body, false
	}
	kept := make([]any, 0, len(items))
	for _, value := range items {
		item, _ := value.(map[string]any)
		encrypted, _ := item["encrypted_content"].(string)
		if item["type"] == "reasoning" && encrypted != "" {
			continue
		}
		kept = append(kept, value)
	}
	if len(kept) == len(items) {
		return body, false
	}
	copy := make(map[string]any, len(body))
	for key, value := range body {
		copy[key] = value
	}
	copy["input"] = kept
	return copy, true
}

func excelEncryptedContentRejected(status int, body []byte) bool {
	if status != http.StatusBadRequest {
		return false
	}
	// Match Bridge's selected error message, not unrelated echoed request fields.
	message := string(body)
	var payload map[string]any
	if json.Unmarshal(body, &payload) == nil {
		detail, _ := payload["error"].(map[string]any)
		code, _ := detail["code"].(string)
		if strings.TrimSpace(code) == "invalid_encrypted_content" {
			return true
		}
		if text, ok := detail["message"].(string); ok {
			message = text
		} else if text, ok := payload["detail"].(string); ok {
			message = text
		}
	}
	message = strings.ToLower(message)
	return strings.Contains(message, "encrypted_content") || strings.Contains(message, "encrypted-content") || strings.Contains(message, "encrypted content")
}

// forwardExcelResponses is intentionally reached before all Codex identity,
// transform, State, websocket and compact branches in each public ingress.
// Excel normalizes control frames before compatibility conversion. Keep the
// configured semantic/visible distinction while excluding empty transport data.
func excelStreamDataStartsTTFT(data []byte, kind, mode string) bool {
	if kind == "response.failed" || kind == "error" {
		return false
	}
	if strings.HasSuffix(kind, ".delta") && gjson.GetBytes(data, "delta").String() == "" {
		return false
	}
	if (kind == "response.completed" || kind == "response.done") && !openAIStreamDataStartsVisibleOutput(string(data), kind) {
		return false
	}
	return openAIStreamDataStartsTTFT(string(data), kind, false, mode)
}

func (s *OpenAIGatewayService) forwardExcelResponses(ctx context.Context, c *gin.Context, account *Account, body []byte, ingress, promptCacheKey string) (forwardResult *OpenAIForwardResult, forwardErr error) {
	StartExcelDashboardAccount(ctx, account)
	defer func() {
		// Record the returned cause even when a specific stage had no hook.
		// Earlier parser diagnostics own their inputs and attempt attribution.
		excelDashboardRecordForwardError(ctx, forwardErr)
	}()
	beginExcelUpstreamAttempt(c, account)
	diagnostics := &excelUpstreamDiagnostics{}
	flushDiagnostics := func() {
		for _, diagnostic := range diagnostics.drain() {
			s.recordExcelUpstreamDiagnostic(ctx, c, account, diagnostic.status, diagnostic.headers, diagnostic.body, diagnostic.cause, false, true)
		}
	}
	// Excel publishes identities from its own catalog, not a prior provider attempt.
	clearGrokResponsesClientToolMapping(c)
	clearOpenAIResponsesClientToolMapping(c)
	clearOpenAIResponsesNamespaceNames(c)
	setCodexToolNameReverse(c, nil)
	// Excel has no native image tool; optional declarations are dropped for this
	// attempt only, leaving the caller's body intact for failover.
	body = stripOptionalOpenAIImageGenerationTools(body)
	excelSettings := excelRequestSettings(ctx, s.settingService, account)
	if excelSettings.ConfigUnavailable {
		_ = writeExcelHTTPError(c, ingress, http.StatusServiceUnavailable, "upstream_error", "The service is temporarily unavailable.", nil)
		return nil, fmt.Errorf("Excel configuration unavailable")
	}
	// Every direct Excel transport exit owns a safe public response. Scheduling
	// blocks remain private so the caller can select another eligible account.
	defer func() {
		var failover *UpstreamFailoverError
		if forwardErr != nil && !IsModelRouterBlocked(forwardErr) && !errors.As(forwardErr, &failover) && !c.Writer.Written() {
			_ = writeExcelHTTPError(c, ingress, http.StatusBadGateway, "server_error", "The upstream service could not complete the request.", nil)
		}
	}()
	exhaustion := &excelRetryExhaustion{}
	c.Set(excelRetryExhaustionKey, exhaustion)
	start := time.Now()
	ctx = withExcelIdentity(ctx, c)
	ctx = withExcelErrorRedactor(ctx, excelNativeErrorRedactor("", c.Request.Header))
	ctx, degradations := withExcelDegradations(ctx)
	beginUpstreamResponseModelObservation(c)
	SetActualOpenAIUpstreamEndpoint(c, excelResponsesEndpoint)
	writeError := func(status int, _ string) {
		// Parser, schema, model and conversion diagnostics remain private. Queue
		// keepalives may already have committed HTTP 200 before this boundary.
		kind, message := "invalid_request_error", "Invalid request."
		if status >= http.StatusInternalServerError {
			kind, message = "server_error", "The upstream service could not complete the request."
		}
		_ = writeExcelHTTPError(c, ingress, status, kind, message, nil)
	}
	if isOpenAIResponsesCompactPath(c) || strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
		err := fmt.Errorf("Excel protocol does not support websocket or responses/compact")
		writeError(400, err.Error())
		return nil, err
	}
	originalModel := gjson.GetBytes(body, "model").String()
	if IsExplicitImageGenerationIntent("", originalModel, body) {
		err := fmt.Errorf("Excel image generation requires the non-streaming Images API")
		writeError(http.StatusBadRequest, err.Error())
		return nil, err
	}
	clientStream := gjson.GetBytes(body, "stream").Bool()
	if ingress != "responses" {
		if err := validateExcelCompatTools(body); err != nil {
			excelDashboardObserve(ctx).report("compat_tool_declaration", "", body, err)
			writeError(http.StatusBadRequest, err.Error())
			return nil, err
		}
	}
	evidence := excelDashboardObserve(ctx)
	var incoming map[string]any
	if decodeErr := evidence.decodeRequest("request_json", body, &incoming); decodeErr != nil || incoming == nil {
		if decodeErr == nil {
			evidence.report("request_json", "", body, fmt.Errorf("expected a JSON object"))
		}
		err := fmt.Errorf("invalid Excel request body")
		writeError(http.StatusBadRequest, err.Error())
		return nil, err
	}
	// Degrade on the raw request as well: typed compatibility conversion would
	// otherwise drop these declarations without recording that it happened.
	clientChoice, hasClientChoice := incoming["tool_choice"]
	toolsDisabled := excelToolsDisabled(incoming)
	ctx = withExcelToolGuidanceChoice(ctx, incoming)
	normalizeExcelOutputFormats(ctx, account, incoming)
	for _, key := range excelUnsupportedRequestFields {
		value, exists := incoming[key]
		if !exists || value == nil {
			continue
		}
		if key == "tool_choice" {
			delete(incoming, key)
			continue
		}
		recordExcelDegradation(ctx, account, incoming, key, key)
	}
	emptyOutputs, err := excelValidateCompatHistory(incoming, ingress, evidence)
	if err != nil {
		evidence.report("compat_history", "/messages", incoming["messages"], err)
		writeError(400, err.Error())
		return nil, err
	}
	// Excel evaluates the raw permission after conversion, rather than using
	// compatibility structs' boolean validation or synthesized defaults.
	conversionInput := incoming
	if ingress != "responses" {
		conversionInput = make(map[string]any, len(incoming))
		for key, value := range incoming {
			if key != "parallel_tool_calls" {
				conversionInput[key] = value
			}
		}
	}
	responsesBody, err := json.Marshal(conversionInput)
	if err != nil {
		return nil, err
	}
	switch ingress {
	case "chat":
		if gjson.GetBytes(body, "messages").Exists() {
			var chat apicompat.ChatCompletionsRequest
			if err := evidence.decodeRequest("chat_conversion_json", responsesBody, &chat); err != nil {
				writeError(400, err.Error())
				return nil, err
			}
			req, err := apicompat.ChatCompletionsToResponses(&chat)
			if err != nil {
				evidence.report("chat_conversion", "", responsesBody, err)
				writeError(400, err.Error())
				return nil, err
			}
			responsesBody, err = json.Marshal(req)
			if err != nil {
				return nil, err
			}
		}
	case "messages":
		var message apicompat.AnthropicRequest
		if err := evidence.decodeRequest("messages_conversion_json", body, &message); err != nil {
			writeError(400, err.Error())
			return nil, err
		}
		req, err := apicompat.AnthropicToResponses(&message)
		if err != nil {
			evidence.report("messages_conversion", "", body, err)
			writeError(400, err.Error())
			return nil, err
		}
		responsesBody, err = json.Marshal(req)
		if err != nil {
			return nil, err
		}
	}
	var original map[string]any
	if decodeErr := evidence.decodeRequest("responses_conversion_json", responsesBody, &original); decodeErr != nil || original == nil {
		if decodeErr == nil {
			evidence.report("responses_conversion_json", "", responsesBody, fmt.Errorf("expected a JSON object"))
		}
		err := fmt.Errorf("invalid Excel Responses body")
		writeError(400, err.Error())
		return nil, err
	}
	excelRestoreCompatEmptyOutputs(original, emptyOutputs)
	if hasClientChoice {
		// Preserve full names, namespaces and kinds before typed adapters narrow
		// the protocol-specific choice object.
		original["tool_choice"] = clientChoice
	}
	if toolsDisabled {
		original["tool_choice"] = "none"
	}
	// Preserve the raw value and presence across typed compatibility defaults:
	// omission permits multiple calls, while null and non-booleans do not.
	if value, exists := incoming["parallel_tool_calls"]; exists {
		original["parallel_tool_calls"] = value
	} else {
		delete(original, "parallel_tool_calls")
	}
	if ingress == "messages" {
		if choice, ok := clientChoice.(map[string]any); ok && choice["disable_parallel_tool_use"] == true {
			original["parallel_tool_calls"] = false
		}
	}
	if management, valid := incoming["context_management"].([]any); valid {
		original["context_management"] = management
	}
	original["model"] = originalModel
	if promptCacheKey != "" {
		original["prompt_cache_key"] = promptCacheKey
	}
	identityInput := original["input"]
	scope, _, _, err := excelSessionScope(ctx, account, original, identityInput)
	if err != nil {
		writeError(400, err.Error())
		return nil, err
	}
	if err := excelCollectRequestTools(original); err != nil {
		evidence.report("tool_declaration", "/tools", original, err)
		writeError(400, err.Error())
		return nil, err
	}
	// Response metadata reflects the effective declared catalog, independently
	// of the downgraded transport and authorization catalogs.
	clientTools, _ := original["tools"].([]any)
	clientTools = cloneExcelTools(clientTools)
	degradeExcelUnsupportedTools(ctx, account, original)
	prepared, err := prepareExcelToolsObserved(original, evidence)
	if err != nil {
		writeError(400, err.Error())
		return nil, err
	}
	if err := prepared.freezePolicy(original, excelSettings.ToolFilter); err != nil {
		evidence.report("tool_policy", "/tool_choice", original["tool_choice"], err)
		writeError(400, err.Error())
		return nil, err
	}
	catalog := prepared.catalog
	toolOptions := prepared.options
	toolOptions.declared = cloneExcelTools(clientTools)
	// Use the request settings snapshot when resolving inherited model defaults.
	ctx = withOpenAIExcelTempUnschedulableRules(ctx, excelSettings)
	modelRouterSnapshot := s.settingService.GetOpenAIModelRouterBlockSnapshot(ctx)
	ctx = withModelRouterSchedulingModel(ctx, account, originalModel)
	parent, runtimeAccount, err := s.resolveExcelForwardAccount(ctx, account, excelSettings)
	if err != nil {
		writeError(http.StatusServiceUnavailable, "Excel parent account unavailable")
		return nil, err
	}
	account = runtimeAccount
	upstreamModel, err := resolveExcelUpstreamModel(account, originalModel)
	if err != nil {
		writeError(400, err.Error())
		return nil, err
	}
	fastBillingTier := excelFastBillingTier(account, excelSettings, upstreamModel)
	billingModel, err := resolveExcelBillingModel(upstreamModel)
	if err != nil {
		return nil, err
	}
	var apiKey *APIKey
	if v, ok := c.Get("api_key"); ok {
		apiKey, _ = v.(*APIKey)
	}
	if priced, _ := s.hasIdentifiedOpenAIResponsePricing(ctx, billingModel, apiKey); s.billingService == nil || !priced {
		err := fmt.Errorf("Excel billing model %q has no configured pricing", billingModel)
		writeError(503, err.Error())
		return nil, err
	}
	if err := excelSettings.ToolTransport.Validate(); err != nil {
		writeError(infraerrors.Code(err), err.Error())
		return nil, err
	}
	if err := prepared.selectProtocol(excelSettings.ToolTransport, upstreamModel, excelSettings.JSONRawFields); err != nil {
		evidence.report("tool_protocol", "/tools", prepared.tools, err)
		writeError(400, err.Error())
		return nil, err
	}
	toolOptions = prepared.options
	toolOptions.blockUpstreamIDE = s.blockUpstreamIDEEvents(ctx)
	toolOptions.declared = cloneExcelTools(clientTools)
	// Validate before spending any upload or upstream request.
	raw, err := json.Marshal(original)
	if err != nil {
		return nil, err
	}
	if _, err = normalizeExcelResponsesBodyPrepared(ctx, account, raw, identityInput, clientStream, prepared, excelSettings); err != nil {
		writeError(400, err.Error())
		return nil, err
	}
	// Report dropped/degraded fields before any body is committed, reusing the
	// same response-header mechanism as image degradation.
	markDegraded := func() {
		if value := degradations.headerValue(); value != "" && !c.Writer.Written() {
			c.Header(excelRequestDegradedHeader, value)
		}
	}
	markDegraded()
	// Reuse the parent projection captured for this request's model resolution.
	token, _, err := s.GetAccessToken(ctx, parent)
	if err != nil {
		writeError(http.StatusServiceUnavailable, "Excel parent account unavailable")
		return nil, err
	}
	headerRequest, err := s.buildExcelUpstreamRequest(ctx, account, parent, raw, token)
	if err != nil {
		return nil, err
	}
	ctx = withExcelErrorRedactor(ctx, excelNativeErrorRedactor(token, c.Request.Header, headerRequest.Header))
	redaction := excelRequestErrorRedactor(ctx, c, parent, account)
	ctx = withExcelErrorRedactor(ctx, redaction)
	c.Request = c.Request.WithContext(withExcelErrorRedactor(c.Request.Context(), redaction))
	prepared.options.redaction = redaction
	toolOptions.redaction = redaction
	quotaObservationAccount := codexQuotaAccountForRequest(parent, headerRequest.Header)
	proxy, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, headerRequest.URL.String())
	if err != nil {
		return nil, err
	}
	send := func(req *http.Request) (*http.Response, error) {
		req = req.WithContext(WithHTTPUpstreamRedirectsDisabled(req.Context()))
		return s.httpUpstream.Do(req, proxy, parent.ID, parent.Concurrency)
	}
	doUpload := func(req *http.Request) (*http.Response, error) {
		return captureExcelDashboardHTTP(s.httpUpstream, req, "upload", send)
	}
	pictures := s.excelPictureProcessor()
	opts := excelPictureOptions{}
	maxFileBytes := int64(256 << 20)
	if s.cfg != nil {
		if s.cfg.Gateway.MaxBodySize > 0 {
			maxFileBytes = s.cfg.Gateway.MaxBodySize
		}
		if n := s.cfg.Server.MaxRequestBodySize; n > 0 && n < maxFileBytes {
			maxFileBytes = n
		}
	}
	recoverySource, err := rewriteExcelInputFiles(ctx, original, maxFileBytes, time.Duration(pictures.cfg.UploadTimeoutSeconds)*time.Second, headerRequest.Header, doUpload)
	if err != nil {
		status := http.StatusBadRequest
		var uploadErr *excelPictureUploadError
		if errors.As(err, &uploadErr) {
			status = http.StatusBadGateway
		}
		writeError(status, err.Error())
		return nil, err
	}
	encryptedRetried := false
	retryIndex := 0
	retryWait := &excelRetryWaitState{}
	consumeRetry := func(ctx context.Context, headers http.Header) (bool, error) {
		if retryIndex >= len(excelSettings.RetryIntervals) {
			exhaustion.exhausted.Store(retryIndex > 0 && ctx.Err() == nil)
			return false, nil
		}
		delay := excelRetryDelay(excelSettings.RetryIntervals[retryIndex], headers)
		retryIndex++
		finishWait := retryWait.begin()
		defer finishWait()
		return true, excelWaitRetry(ctx, delay)
	}
	{
		pictureRetryIndex := 0
		rewritten, err := pictures.Rewrite(ctx, recoverySource, parent.ID, headerRequest.Header, doUpload, opts)
		if err != nil {
			writeError(400, err.Error())
			return nil, err
		}
		raw, err = json.Marshal(rewritten.Body)
		if err != nil {
			return nil, err
		}
		normalized, err := normalizeExcelResponsesBodyPrepared(ctx, account, raw, identityInput, clientStream, prepared, excelSettings)
		if err != nil {
			writeError(400, err.Error())
			return nil, err
		}
		// A canceled stream can return while its retry is still unwinding. Publish
		// immutable wire snapshots so usage counting never races that recovery.
		var normalizedMu sync.RWMutex
		requestBody := func() []byte {
			normalizedMu.RLock()
			defer normalizedMu.RUnlock()
			return normalized
		}
		reasoningEffort := gjson.GetBytes(normalized, "reasoning_effort").String()
		// The Responses transport uses the existing response-header timeout. Image
		// uploads retain their separate deadline and never inherit this timeout.
		requestOnce := func(attemptCtx context.Context, wireBody []byte, kind string) (*http.Response, error) {
			attemptCtx = WithHTTPUpstreamResponseHeaderTimeout(attemptCtx, s.openAIFirstOutputTimeout(reasoningEffort))
			attemptCtx = excelDashboardPendingPrompt(attemptCtx, prepared.dashboardPrompt)
			retryRequest, e := s.buildExcelUpstreamRequest(attemptCtx, account, parent, wireBody, token)
			if e != nil {
				return nil, e
			}
			upstreamStart := time.Now()
			r, e := captureExcelDashboardHTTP(s.httpUpstream, retryRequest, kind, send)
			if canceled := attemptCtx.Err(); canceled != nil {
				if r != nil && r.Body != nil {
					_ = r.Body.Close()
				}
				return nil, canceled
			}
			if e != nil && r != nil && r.Body != nil {
				_ = r.Body.Close()
			}
			if e == nil {
				// Instrument the raw body before the Excel adapter can emit events
				// or keepalives. Each HTTP attempt has its own timing origin.
				trackResponseFirstByte(r, upstreamStart)
				s.guardOpenAIModelRouterResponse(retryRequest, r, account, modelRouterSnapshot, openAIOutboundRequestModel(retryRequest))
			}
			return r, e
		}
		// Preserve the raw attempt's timing when inspecting HTTP retry permission.
		attemptFirstByte := func(r *http.Response) *FirstByteTracker {
			if guarded, ok := r.Body.(*openAIModelRouterBody); ok {
				if tracked, ok := guarded.source.(*firstByteReadCloser); ok {
					return tracked.tracker
				}
			}
			return responseFirstByteTracker(r, start)
		}
		requestWithRetry := func(attemptCtx context.Context, kind string) (*http.Response, error) {
			for {
				if e := attemptCtx.Err(); e != nil {
					return nil, e
				}
				r, e := requestOnce(attemptCtx, requestBody(), kind)
				kind = "retry"
				if e != nil {
					return nil, e
				}
				var retryable, retryableKnown bool
				var retryFailure []byte
				if r.StatusCode >= 400 {
					tracker := attemptFirstByte(r)
					errorBody := s.readUpstreamErrorBody(r)
					retryFailure = errorBody
					_ = r.Body.Close()
					r.Body = &firstByteReadCloser{ReadCloser: io.NopCloser(bytes.NewReader(errorBody)), tracker: tracker}
					var payload map[string]any
					if json.Unmarshal(errorBody, &payload) == nil {
						if excelQuotaExhausted(payload) {
							return r, nil
						}
						retryable, retryableKnown = excelResponseRetryable(payload)
					}
					if retryableKnown && !retryable {
						return r, nil
					}
				}
				// Bridge recovers HTTP rejections, not errors inside an accepted SSE
				// response. This loop is also used by pre-business rate-limit retries;
				// control-plane keepalives do not make such recovery unsafe.
				if r.StatusCode == http.StatusBadRequest && !encryptedRetried {
					if kept, changed := excelWithoutEncryptedReasoning(recoverySource); changed {
						tracker := attemptFirstByte(r)
						errorBody := s.readUpstreamErrorBody(r)
						_ = r.Body.Close()
						r.Body = &firstByteReadCloser{ReadCloser: io.NopCloser(bytes.NewReader(errorBody)), tracker: tracker}
						if excelEncryptedContentRejected(r.StatusCode, errorBody) {
							var wire map[string]any
							if e = decodeExcelRequestJSON(requestBody(), &wire); e != nil {
								return nil, e
							}
							wire, _ = excelWithoutEncryptedReasoning(wire)
							nextBody, marshalErr := json.Marshal(wire)
							if marshalErr != nil {
								return nil, marshalErr
							}
							normalizedMu.Lock()
							normalized = nextBody
							normalizedMu.Unlock()
							// Filter the prepared wire body instead of rebuilding it: task,
							// turn, tool identities and rewritten pictures remain identical.
							recoverySource = kept
							encryptedRetried = true
							diagnostics.remember(r.StatusCode, r.Header, retryFailure, nil)
							_ = r.Body.Close()
							continue
						}
					}
				}
				// Both initial HTTP failures and pre-business SSE reconnects enter
				// this loop. Heartbeats do not prohibit dedicated image recovery.
				if retryOpts, retry := pictures.NextRetry(parent.ID, rewritten, r.StatusCode, pictureRetryIndex, false); retry {
					_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
					_ = r.Body.Close()
					pictureRetryIndex++
					nextPictures, rewriteErr := pictures.Rewrite(attemptCtx, recoverySource, parent.ID, headerRequest.Header, doUpload, retryOpts)
					if rewriteErr != nil {
						return nil, rewriteErr
					}
					nextRaw, marshalErr := json.Marshal(nextPictures.Body)
					if marshalErr != nil {
						return nil, marshalErr
					}
					nextBody, normalizeErr := normalizeExcelResponsesBodyPrepared(attemptCtx, account, nextRaw, identityInput, clientStream, prepared, excelSettings)
					if normalizeErr != nil {
						return nil, normalizeErr
					}
					normalizedMu.Lock()
					normalized = nextBody
					normalizedMu.Unlock()
					rewritten = nextPictures
					diagnostics.remember(r.StatusCode, r.Header, retryFailure, nil)
					continue
				}
				matched := excelRetryHTTPStatus(r.StatusCode, excelSettings.RetryStatusCodes)
				if retryableKnown {
					matched = retryable
				}
				if !matched || retryIndex >= len(excelSettings.RetryIntervals) {
					exhaustion.exhausted.Store(matched && retryIndex > 0 && attemptCtx.Err() == nil)
					return r, nil
				}
				diagnostics.remember(r.StatusCode, r.Header, retryFailure, nil)
				_ = r.Body.Close()
				if _, e = consumeRetry(attemptCtx, r.Header); e != nil {
					return nil, e
				}
			}
		}
		c.Set(excelTextStreamStateKey, (*excelStreamState)(nil))
		resp, err := requestWithRetry(ctx, "initial")
		flushDiagnostics()
		if err != nil {
			transportErr := s.handleOpenAIUpstreamTransportError(withTempUnschedulableModel(ctx, []string{upstreamModel}), c, account, err, false)
			s.recordExcelUpstreamDiagnostic(ctx, c, account, 0, nil, nil, err, false)
			var failover *UpstreamFailoverError
			if errors.As(transportErr, &failover) {
				// Internal transport policy consumed the original cause. Only the
				// public body crosses the scheduler's final error writer boundary.
				public := *failover
				public.ResponseBody, _ = json.Marshal(map[string]any{"error": excelSafeErrorDetail(nil)})
				public.HideResponseBodyInError = true
				return nil, &public
			}
			if IsModelRouterBlocked(transportErr) {
				return nil, transportErr
			}
			return nil, excelSafeError(transportErr)
		}
		if resp.StatusCode >= 400 {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
				return s.handleExcelHTTPClientError(ctx, resp, c, account, ingress, upstreamModel)
			}
			return s.handleExcelHTTPError(ctx, resp, c, account, parent, upstreamModel, ingress)
		}
		if len(rewritten.Degraded) > 0 {
			c.Header("X-Excel-Image-Degraded", "true")
			logger.L().Warn("Excel request contains explicit image omission placeholders")
		}
		markDegraded()
		var responseHeadersMu sync.Mutex
		selectedHeaders := resp.Header.Clone()
		selectedStatus := resp.StatusCode
		// Request ID of the last attempt that actually returned a response. A
		// failed reconnect clears the selected diagnostics but keeps attribution.
		selectedRequestID := resp.Header.Get("x-request-id")
		selectedFirstByte := attemptFirstByte(resp)
		if len(excelSettings.RetryIntervals) > 0 {
			// Attempt metadata cannot be committed by a keepalive before the
			// retry loop selects the response. Retain it only in the final result.
			resp.Header = make(http.Header)
		}
		resp.Header.Set("Content-Type", "text/event-stream")
		toolOptions.deferToolPreviews = ingress == "messages"
		toolOptions.suppressFailedToolRetention = !clientStream
		ttftMode := s.openAITTFTMode(ctx)
		toolOptions.runtime = &excelStreamRuntime{settings: excelSettings, wait: retryWait, exhaustion: exhaustion, diagnose: diagnostics.stage,
			observeOutput: func(data []byte, kind string) {
				// Synthetic terminal failures and control events cannot supply a token.
				if !clientStream || !excelStreamDataStartsTTFT(data, kind, ttftMode) {
					return
				}
				responseHeadersMu.Lock()
				selectedFirstByte.RecordOutputAt(time.Now())
				responseHeadersMu.Unlock()
			},
			headers: func() http.Header {
				responseHeadersMu.Lock()
				defer responseHeadersMu.Unlock()
				return selectedHeaders.Clone()
			},
			count: func(output []any) (map[string]any, error) {
				return excelEstimateUsage(requestBody(), upstreamModel, output)
			},
			retry: func(retryCtx context.Context, headers http.Header) (io.ReadCloser, error) {
				responseHeadersMu.Lock()
				hints := selectedHeaders.Clone()
				responseHeadersMu.Unlock()
				if hints == nil {
					hints = make(http.Header)
				}
				for key, values := range headers {
					hints[key] = append([]string(nil), values...)
				}
				ok, e := consumeRetry(retryCtx, hints)
				if e != nil || !ok {
					return nil, e
				}
				r, e := requestWithRetry(retryCtx, "retry")
				if e != nil {
					responseHeadersMu.Lock()
					selectedHeaders, selectedStatus = nil, 0
					responseHeadersMu.Unlock()
					// An accepted SSE request can only finish with its stream error.
					// Cool down the route without introducing transport failover/replay.
					if s.rateLimitService != nil && retryCtx.Err() == nil && !errors.Is(e, context.Canceled) && !IsModelRouterBlocked(e) {
						stateCtx, done := openAIAccountStateContext(retryCtx)
						s.rateLimitService.HandleTempUnschedulable(stateCtx, account, 0, []byte(sanitizeUpstreamErrorMessage(e.Error())), upstreamModel)
						done()
					}
					return nil, e
				}
				responseHeadersMu.Lock()
				selectedHeaders = r.Header.Clone()
				selectedStatus = r.StatusCode
				selectedRequestID = r.Header.Get("x-request-id")
				selectedFirstByte = attemptFirstByte(r)
				responseHeadersMu.Unlock()
				if r.StatusCode >= 400 {
					defer r.Body.Close()
					return nil, &excelRetryHTTPError{status: r.StatusCode, headers: r.Header.Clone(), body: s.readUpstreamErrorBody(r), retryExhausted: exhaustion.exhausted.Load(), receivedHTTP: true}
				}
				return excelDashboardResponseBody(r, r.Body), nil
			},
		}
		if excelSettings.ProtocolRepairEnabled {
			toolOptions.runtime.preparedBody = requestBody
			toolOptions.runtime.hardTimeout = s.openAIFirstOutputTimeout(reasoningEffort)
			toolOptions.runtime.keepalive = 15 * time.Second
			if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
				idleHalf := time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second / 2
				if idleHalf < toolOptions.runtime.keepalive {
					toolOptions.runtime.keepalive = idleHalf
				}
			}
			toolOptions.runtime.protocolRepair = func(repairCtx context.Context, wireBody []byte) (io.ReadCloser, error) {
				// The caller has already closed the original body and released the
				// shared parent slot. Never re-enter requestWithRetry or uploads.
				if !diagnostics.accept(repairCtx, func() {
					responseHeadersMu.Lock()
					selectedHeaders, selectedStatus = nil, 0
					responseHeadersMu.Unlock()
				}) {
					return nil, context.Canceled
				}
				r, repairErr := requestOnce(repairCtx, wireBody, "repair")
				if repairErr != nil {
					diagnostics.accept(repairCtx, func() {
						diagnostics.final = &excelUpstreamDiagnostic{cause: repairErr}
					})
					return nil, fmt.Errorf("Excel protocol repair request failed: %w", repairErr)
				}
				var failure []byte
				if r.StatusCode >= 400 {
					failure = s.readUpstreamErrorBody(r)
					_ = r.Body.Close()
				}
				if !diagnostics.accept(repairCtx, func() {
					responseHeadersMu.Lock()
					selectedHeaders, selectedStatus = r.Header.Clone(), r.StatusCode
					selectedRequestID = r.Header.Get("x-request-id")
					responseHeadersMu.Unlock()
					if r.StatusCode >= 400 {
						diagnostics.final = &excelUpstreamDiagnostic{status: r.StatusCode, headers: r.Header.Clone(), body: append([]byte(nil), failure...), cause: fmt.Errorf("Excel protocol repair returned HTTP %d", r.StatusCode)}
					}
				}) {
					if r.StatusCode < 400 {
						_ = r.Body.Close()
					}
					return nil, context.Canceled
				}
				if r.StatusCode >= 400 {
					return nil, fmt.Errorf("Excel protocol repair request rejected")
				}
				body := &excelDiagnosticReadCloser{ReadCloser: r.Body, observe: func(readErr error) {
					diagnostics.rememberFinal(r.StatusCode, r.Header, nil, readErr)
				}}
				return excelDashboardResponseBody(r, body), nil
			}
		}
		adapted := newExcelStreamBodyWithOptions(ctx, excelDashboardResponseBody(resp, resp.Body), catalog, scope, 15*time.Second, ingress != "responses", toolOptions)
		resp.Body = adapted
		c.Set(excelTextStreamStateKey, adapted.state)
		var result *OpenAIForwardResult
		var handleErr error
		originalWriter := c.Writer
		delivery := &excelDeliveryWriter{ResponseWriter: originalWriter}
		c.Writer = delivery
		defer func() { c.Writer = originalWriter }()
		switch ingress {
		case "chat":
			if clientStream {
				result, handleErr = s.handleChatStreamingResponse(ctx, resp, c, account, originalModel, billingModel, upstreamModel, start, len(body), false)
			} else {
				result, handleErr = s.handleChatBufferedStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, start, false)
			}
		case "messages":
			if clientStream {
				result, handleErr = s.handleAnthropicStreamingResponse(ctx, resp, c, account, originalModel, billingModel, upstreamModel, start)
			} else {
				result, handleErr = s.handleAnthropicBufferedStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, start)
			}
		default:
			result = &OpenAIForwardResult{}
			if clientStream {
				var r *openaiStreamingResult
				r, handleErr = s.handleStreamingResponseWithReasoning(ctx, resp, c, account, start, originalModel, upstreamModel, reasoningEffort, false)
				if r != nil {
					result.FirstTokenMs = r.firstTokenMs
					result.StreamFirstEventMs = r.streamFirstEventMs
					result.ResponseID = r.responseID
				}
			} else {
				var r *openaiNonStreamingResult
				r, handleErr = s.handleNonStreamingResponse(ctx, resp, c, account, originalModel, upstreamModel)
				if r != nil {
					result.ResponseID = r.responseID
				}
			}
		}
		if delivery.err != nil {
			handleErr = delivery.err
		} else if ctx.Err() != nil {
			handleErr = ctx.Err()
		} else if handleErr == nil && delivery.Size() <= 0 {
			handleErr = fmt.Errorf("Excel response was not delivered")
		}
		// Completed-frame reads synchronize the pending transaction, but only
		// the HTTP owner's successful final write authorizes replay publication.
		deliveryTerminal, _, deliveryUsage, deliveryProtocolErr := adapted.state.snapshot()
		adapted.confirmDelivery(handleErr == nil && deliveryTerminal == "response.completed" && deliveryProtocolErr == nil && excelUsagePresent(deliveryUsage))
		_ = adapted.Close()
		<-adapted.done
		terminal, response, usage, protocolErr := adapted.state.snapshot()
		repairDiagnostic := diagnostics.seal()
		adapted.state.mu.Lock()
		finalHTTPError := adapted.state.finalHTTPError
		quotaDetail := cloneExcelObject(adapted.state.quotaDetail)
		diagnosticBody := append([]byte(nil), adapted.state.diagnosticBody...)
		adapted.state.mu.Unlock()
		flushDiagnostics()
		if protocolErr != nil && !IsModelRouterBlocked(protocolErr) {
			responseHeadersMu.Lock()
			diagnosticHeaders := selectedHeaders.Clone()
			diagnosticStatus := selectedStatus
			responseHeadersMu.Unlock()
			// The gateway's 502 is not an upstream HTTP response. Accepted SSE
			// retains its actual 200, and reconnect HTTP errors own their status.
			if finalHTTPError != nil {
				diagnosticHeaders = finalHTTPError.headers
				if finalHTTPError.receivedHTTP {
					diagnosticStatus = finalHTTPError.status
				}
			}
			diagnosticCause := protocolErr
			if repairDiagnostic != nil {
				diagnosticStatus, diagnosticHeaders, diagnosticBody = repairDiagnostic.status, repairDiagnostic.headers, repairDiagnostic.body
				if repairDiagnostic.cause != nil {
					diagnosticCause = repairDiagnostic.cause
				}
			}
			s.recordExcelUpstreamDiagnostic(ctx, c, account, diagnosticStatus, diagnosticHeaders, diagnosticBody, diagnosticCause, false)
		}
		// The repair callback commits only in-memory facts. Account policy uses
		// the existing bounded context on the HTTP owner, outside the seal lock.
		if repairDiagnostic != nil && repairDiagnostic.status >= 400 && account.ShouldHandleErrorCode(repairDiagnostic.status) {
			stateCtx, cancel := openAIAccountStateContext(ctx)
			s.rateLimitService.handleExcelUpstreamError(stateCtx, account, parent, repairDiagnostic.status, repairDiagnostic.headers, s.redactAgentIdentitySensitiveBody(stateCtx, account, repairDiagnostic.body), upstreamModel)
			cancel()
		}
		if finalHTTPError != nil && account.ShouldHandleErrorCode(finalHTTPError.status) {
			stateCtx, cancel := openAIAccountStateContext(ctx)
			s.rateLimitService.handleExcelUpstreamError(stateCtx, account, parent, finalHTTPError.status, finalHTTPError.headers, s.redactAgentIdentitySensitiveBody(stateCtx, account, finalHTTPError.body), upstreamModel)
			cancel()
		} else if finalHTTPError == nil && quotaDetail != nil {
			// A structured quota fact can settle the Excel scope without inventing
			// an HTTP status for an accepted SSE response.
			stateCtx, cancel := openAIAccountStateContext(ctx)
			quotaBody, _ := json.Marshal(map[string]any{"error": quotaDetail})
			responseHeadersMu.Lock()
			quotaHeaders := selectedHeaders.Clone()
			responseHeadersMu.Unlock()
			if quotaHeaders == nil {
				quotaHeaders = make(http.Header)
			}
			for key, values := range excelSafeRetryHeaders(response) {
				quotaHeaders[key] = values
			}
			s.rateLimitService.handleExcelTextQuota(stateCtx, account, parent, quotaHeaders, quotaBody)
			cancel()
		}
		if result == nil {
			result = &OpenAIForwardResult{}
		}
		result.Model = originalModel
		result.UpstreamModel = upstreamModel
		result.BillingModel = billingModel
		result.ServiceTier = fastBillingTier
		result.UpstreamEndpoint = excelResponsesEndpoint
		responseHeadersMu.Lock()
		result.UpstreamHeaders = selectedHeaders.Clone()
		lastRequestID := selectedRequestID
		// Compatibility handlers observe the adapted stream, not raw upstream
		// bytes. Publish only the selected HTTP attempt's measurement, even nil.
		result.FirstByteMs = selectedFirstByte.Value()
		result.FirstTokenMs, result.StreamFirstEventMs = selectedFirstByte.OutputLatencies()
		responseHeadersMu.Unlock()
		// Replace compatibility-handler observations, including empty output.
		c.Set(OpsTimeToFirstTokenMsKey, nil)
		c.Set(OpsStreamFirstEventLatencyMsKey, nil)
		if result.FirstTokenMs != nil {
			SetOpsLatencyMs(c, OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		if result.StreamFirstEventMs != nil {
			SetOpsLatencyMs(c, OpsStreamFirstEventLatencyMsKey, int64(*result.StreamFirstEventMs))
		}
		if finalHTTPError != nil && len(finalHTTPError.headers) > 0 {
			if result.UpstreamHeaders == nil {
				result.UpstreamHeaders = make(http.Header)
			}
			for key, values := range finalHTTPError.headers {
				result.UpstreamHeaders[key] = append([]string(nil), values...)
			}
		}
		// Only explicit global Codex headers update the shared quota resource.
		s.UpdateCodexUsageSnapshotFromHeaders(ctx, account.ID, result.UpstreamHeaders, quotaObservationAccount)
		result.RequestID = result.UpstreamHeaders.Get("x-request-id")
		if result.RequestID == "" {
			result.RequestID = lastRequestID
		}
		result.Stream = clientStream
		result.Duration = time.Since(start)
		result.UpstreamTerminalEvent = terminal
		// Compatibility handlers may retain interim usage or estimate tokens.
		// Excel billing accepts only terminal measurements or this request's local completion count.
		result.Usage = OpenAIUsage{}
		result.BillableFailure = false
		// Policy failures stay typed for the ingress handler and never acquire
		// terminal usage or the ordinary Excel failure/retry representation.
		if IsModelRouterBlocked(protocolErr) {
			handleErr = protocolErr
		}
		if IsModelRouterBlocked(handleErr) {
			result.UpstreamError = true
			result.StreamCompleted = false
			result.ResponsesFinalUsageCaptured = false
			result.ExcelLocalUsageCaptured = false
			return result, handleErr
		}
		adapted.state.mu.Lock()
		localUsage := adapted.state.localUsage
		adapted.state.mu.Unlock()
		result.ExcelLocalUsageCaptured = localUsage && excelUsagePresent(usage)
		result.ResponsesFinalUsageCaptured = !localUsage && excelUsagePresent(usage)
		if excelUsagePresent(usage) {
			result.Usage = excelUsage(usage)
		} else {
			logger.L().Warn("Excel response is missing measured usage")
		}
		result.StreamCompleted = terminal == "response.completed" && protocolErr == nil && handleErr == nil && excelUsagePresent(usage)
		result.StreamIncomplete = terminal == "response.incomplete"
		effort := reasoningEffort
		result.ReasoningEffort = &effort
		if response != nil {
			result.ResponseID, _ = response["id"].(string)
			result.UpstreamResponseModel, _ = response["model"].(string)
		}
		// A known token-limit truncation has a successful compatibility representation,
		// while Responses retains its original incomplete event and result semantics.
		truncated := false
		if ingress != "responses" && terminal == "response.incomplete" && response != nil {
			if details, ok := response["incomplete_details"].(map[string]any); ok {
				truncated = details["reason"] == "max_output_tokens"
			}
		}
		if protocolErr != nil && !truncated {
			handleErr = protocolErr
			// The correction cause stays inspectable, except a router-policy block:
			// a failed correction must not become a policy error for outer retries.
			if repairDiagnostic != nil && repairDiagnostic.cause != nil && !IsModelRouterBlocked(repairDiagnostic.cause) {
				handleErr = errors.Join(handleErr, repairDiagnostic.cause)
			}
		}
		if handleErr != nil {
			if !c.Writer.Written() {
				if ingress == "responses" {
					if response != nil && terminal == "response.failed" && !excelTextGatewayFailure(c) {
						if !clientStream {
							response["output"] = []any{}
						}
						c.JSON(http.StatusOK, response)
						MarkResponseCommitted(c)
					} else {
						_ = writeExcelHTTPError(c, ingress, http.StatusBadGateway, "server_error", excelPublicFailureMessage, nil)
					}
				} else {
					_ = writeExcelCompatTerminalError(c, ingress, "invalid upstream stream")
				}
			}
			result.UpstreamError = true
			result.BillableFailure = result.ResponsesFinalUsageCaptured
			// Never retain a failover error in the unwrap chain after consuming
			// an adopted stream: bytes or tools may already have reached the client.
			return result, excelSafeError(handleErr)
		}
		if !result.StreamCompleted && !truncated {
			return result, excelSafeError(fmt.Errorf("Excel response did not complete"))
		}
		if value, ok := c.Get(excelUpstreamAttemptKey); ok {
			if attempt, ok := value.(*excelUpstreamAttempt); ok && attempt != nil {
				attempt.final = nil // recovered history is not a current request failure
			}
		}
		return result, nil
	}
}

func excelNativeErrorRedactor(token string, headers ...http.Header) *excelErrorRedactor {
	values := append([]string{token}, excelErrorHeaderCredentials(headers...)...)
	return newExcelErrorRedactor(values...)
}

func (s *OpenAIGatewayService) buildExcelUpstreamRequest(ctx context.Context, account, parent *Account, body []byte, token string) (*http.Request, error) {
	return s.buildExcelProductRequest(ctx, account, parent, basispointsExcelResponsesURL, body, token, headerOverrideBodyModel(body), "application/json", "text/event-stream")
}

func (s *OpenAIGatewayService) resolveExcelForwardAccount(ctx context.Context, account *Account, snapshots ...OpenAIExcelSettings) (*Account, *Account, error) {
	if s == nil || s.accountRepo == nil || account == nil {
		return nil, nil, ErrAccountNotFound
	}
	if testing, _ := ctx.Value(excelConnectionTestKey{}).(bool); !testing {
		latest, err := s.recheckExcelSelectionForAdmission(ctx, account, account.Concurrency)
		if err != nil {
			return nil, nil, err
		}
		account = latest
	}
	parent, err := resolveCredentialAccount(ctx, s.accountRepo, account)
	if err != nil {
		return nil, nil, err
	}
	if reason := excelShadowParentBlockReason(parent); reason != "" {
		return nil, nil, fmt.Errorf("Excel parent unavailable: %s", reason)
	}
	runtimeAccount, err := ComposeExcelShadowRuntimeAccount(account, parent)
	if err != nil {
		return nil, nil, err
	}
	if len(snapshots) > 0 {
		runtimeAccount = withExcelModelDefaults(runtimeAccount, snapshots[0])
	} else {
		runtimeAccount = hydrateExcelModelDefaults(ctx, s.settingService, runtimeAccount)
	}
	return parent, runtimeAccount, nil
}

func (s *OpenAIGatewayService) prepareExcelSession(ctx context.Context, account *Account) (*Account, *Account, string, error) {
	parent, runtimeAccount, err := s.resolveExcelForwardAccount(ctx, account)
	if err != nil {
		return nil, nil, "", err
	}
	token, _, err := s.GetAccessToken(ctx, parent)
	return parent, runtimeAccount, token, err
}

func (s *OpenAIGatewayService) buildExcelProductRequest(ctx context.Context, account, parent *Account, endpoint string, body []byte, token, model, contentType, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI), http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	headers, err := s.buildOpenAIAuthenticationHeaders(ctx, parent, token)
	if err != nil {
		return nil, err
	}
	req.Header = headers
	authorization := headers.Get("Authorization")
	applyExcelProductHeaders(req.Header, parent)
	if userAgent := parent.GetOpenAIUserAgent(); userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header, model)
	pinExcelCredentialHeaders(req.Header, parent, authorization)
	if endpoint != basispointsExcelResponsesURL {
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Accept", accept)
	}
	return req, nil
}
