package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// Evidence belongs to one image request, including its bounded continuation.
// It must not be used by the shared search/editable-file conversation reader.
type openAIImageBackendSubmission string

const (
	openAIImageBackendNotStarted       openAIImageBackendSubmission = "not_started"
	openAIImageBackendPossiblyAccepted openAIImageBackendSubmission = "possibly_accepted"
	openAIImageBackendAccepted         openAIImageBackendSubmission = "accepted"
	openAIImageBackendRejected         openAIImageBackendSubmission = "rejected"
)

type openAIImageBackendEvidence struct {
	Phase                     string
	Submission                openAIImageBackendSubmission
	StartedAt                 time.Time
	ConversationID            string
	UserMessageID             string
	MessageID                 string
	TerminalComplete          bool
	ToolInvoked               *bool
	ToolExecuted              bool
	ToolCallObserved          bool
	ToolCallRejected          bool
	assistantMessageID        string
	assistantChannel          string
	assistantReplyContinuable bool
	Assets                    []openAIImagePointerInfo
	InputFileIDs              map[string]struct{}
	FirstError                *OpenAIImagesUpstreamError
	QuotaReset                time.Time
	quotaResetStructured      bool
	Usage                     OpenAIUsage
	UsagePresence             openAIImageUsagePresence
	turnUsage                 OpenAIUsage
	turnUsagePresence         openAIImageUsagePresence
	finalUsage                OpenAIUsage
	finalUsagePresence        openAIImageUsagePresence
	streamIncomplete          bool
	previousTurnUsage         OpenAIUsage
	previousPresence          openAIImageUsagePresence
	streamNodes               map[string]openAIImageBackendMessageState
	streamMessageID           string
	streamCurrentNode         string
	streamBytes               int
	scopeUncertain            bool
	detailScopeVerified       bool
	recoveryObserved          bool
	observingSource           string
	firstErrorSource          string
	firstErrorPhase           string
}

type openAIImageBackendMessageState struct {
	message map[string]any
	parent  string
}

const (
	openAIImageBackendEvidenceMaxNodes = 256
	openAIImageBackendEvidenceMaxBytes = 64 << 20
)

type openAIImageBackendEvidenceContextKey struct{}

func openAIImageBackendEvidenceFromContext(ctx context.Context) *openAIImageBackendEvidence {
	if ctx == nil {
		return nil
	}
	e, _ := ctx.Value(openAIImageBackendEvidenceContextKey{}).(*openAIImageBackendEvidence)
	return e
}

func (e *openAIImageBackendEvidence) beginTurn(userMessageID ...string) {
	if len(userMessageID) > 0 {
		e.UserMessageID = userMessageID[0]
	}
	e.streamNodes = nil
	e.streamMessageID, e.streamCurrentNode = "", ""
	e.streamBytes = 0
	e.scopeUncertain = false
	e.detailScopeVerified = false
	e.ensureStreamScope()
	e.previousTurnUsage = e.Usage
	e.previousPresence = e.UsagePresence
	e.turnUsage = OpenAIUsage{}
	e.turnUsagePresence = openAIImageUsagePresence{}
	e.finalUsage, e.finalUsagePresence = OpenAIUsage{}, openAIImageUsagePresence{}
	e.streamIncomplete = false
	e.TerminalComplete = false
	e.assistantMessageID = ""
	e.assistantChannel = ""
	e.assistantReplyContinuable = false
	// Execution, assets and the first error deliberately survive continuation.
}

func (e *openAIImageBackendEvidence) observeSubmission(status int) {
	if status >= 200 && status < 300 {
		e.Submission = openAIImageBackendAccepted
	} else if status >= 400 && status < 500 && status != 408 && status != 409 {
		e.Submission = openAIImageBackendRejected
	} else {
		e.Submission = openAIImageBackendPossiblyAccepted
	}
}

func (e *openAIImageBackendEvidence) Observe(data []byte) {
	if strings.TrimSpace(string(data)) == "[DONE]" {
		e.TerminalComplete = true
		return
	}
	if len(data) > openAIImageBackendEvidenceMaxBytes || e.streamBytes+len(data) > openAIImageBackendEvidenceMaxBytes {
		e.scopeUncertain = true
		e.streamCurrentNode = ""
		return
	}
	var event map[string]any
	if json.Unmarshal(data, &event) != nil {
		e.streamIncomplete = true
		e.setError(openAIImageBackendPublicError("upstream_stream_incomplete", ""))
		return
	}
	e.ensureStreamScope()
	e.detailScopeVerified = false
	e.streamBytes += len(data)
	previousSource := e.observingSource
	e.observingSource = "stream"
	defer func() { e.observingSource = previousSource }()
	e.observeStreamObject(event)
}

func (e *openAIImageBackendEvidence) invalidateScope() {
	e.scopeUncertain = true
	e.detailScopeVerified = false
	e.streamMessageID, e.streamCurrentNode = "", ""
	e.rebuildBranchUsage()
}

func (e *openAIImageBackendEvidence) ensureStreamScope() {
	if e.streamNodes != nil {
		return
	}
	e.streamNodes = make(map[string]openAIImageBackendMessageState)
	if openAIWebSandboxValidID(e.UserMessageID) {
		e.streamNodes[e.UserMessageID] = openAIImageBackendMessageState{message: map[string]any{"id": e.UserMessageID, "author": map[string]any{"role": "user"}}}
		e.streamCurrentNode = e.UserMessageID
	}
}

func (e *openAIImageBackendEvidence) observeStreamObject(event map[string]any) {
	if event["o"] == "patch" {
		operations, _ := event["v"].([]any)
		for _, raw := range operations {
			if operation, ok := raw.(map[string]any); ok {
				e.observeStreamObject(operation)
			}
		}
		return
	}
	value, _ := event["v"].(map[string]any)
	envelope := event
	if _, ok := value["message"].(map[string]any); ok {
		envelope = value
	}
	kind, _ := event["type"].(string)
	metadata := strings.Contains(kind, "metadata")
	for _, container := range []map[string]any{event, value} {
		if id, _ := container["conversation_id"].(string); id != "" {
			if !openAIWebSandboxValidID(id) || e.ConversationID != "" && e.ConversationID != id {
				e.scopeUncertain = true
				e.streamCurrentNode = ""
				return
			}
			e.ConversationID = id
		}
	}
	if metadata {
		// Account metadata may provide a reset clock, never output or a turn's
		// billable usage, and is not itself proof of a rejected generation.
		for _, raw := range asOpenAIImageBackendArray(event["blocked_features"]) {
			if feature, ok := raw.(map[string]any); ok && (feature["name"] == "image_gen" || feature["name"] == "image_generation") {
				body, _ := json.Marshal(feature)
				e.observeReset(gjson.ParseBytes(body))
			}
		}
		return
	}
	message, _ := envelope["message"].(map[string]any)
	if message == nil && openAIImageBackendMessageRole(event) != "" {
		message = event
	}
	if message == nil && openAIImageBackendMessageRole(value) != "" {
		message = value
	}
	if event["p"] == "/message" && (event["o"] == "add" || event["o"] == "replace") {
		message = value
	}
	if kind == "input_message" {
		message, _ = event["input_message"].(map[string]any)
		if message == nil {
			message = value
		}
	}
	if message != nil {
		if role := openAIImageBackendMessageRole(message); role == "assistant" || role == "tool" {
			for _, container := range []map[string]any{event, value} {
				if usage, ok := container["usage"].(map[string]any); ok {
					if previous, exists := message["usage"].(map[string]any); exists {
						usage = mergeOpenAIImageBackendMessage(previous, usage)
					}
					message["usage"] = usage
				}
			}
		}
		e.registerStreamMessage(message, envelope)
	} else if patch, _ := event["p"].(string); patch != "" {
		e.applyStreamPatch(event)
	}
	for _, container := range []map[string]any{event, value} {
		if current, ok := container["current_node"].(string); ok {
			e.streamCurrentNode = current
		}
	}
	scoped := e.observeCurrentMessages()
	if len(e.streamNodes) > openAIImageBackendEvidenceMaxNodes {
		e.scopeUncertain = true
		e.streamCurrentNode = ""
		return
	}
	role := openAIImageBackendMessageRole(message)
	if role == "user" || role == "system" || message != nil && !scoped {
		return
	}
	encoded, _ := json.Marshal(event)
	root := gjson.ParseBytes(encoded)
	// Root protocol errors belong to this POST; message and metadata objects
	// are handled only through their verified current-turn lineage above.
	for _, node := range []gjson.Result{root, root.Get("v"), root.Get("response")} {
		e.observeExplicitError(node)
		if scoped || node.Get("error").Exists() || node.Get("error_code").Type == gjson.String || node.Get("error_reason").Type == gjson.String {
			if invoked := node.Get("tool_invoked"); invoked.Type == gjson.True || invoked.Type == gjson.False {
				e.observeToolInvoked(invoked.Bool())
			}
		}
	}
	switch kind {
	case "message_stream_complete", "conversation_complete", "response.completed":
		e.TerminalComplete = true
	}
	// Final protocol usage describes this POST, independently of a branch's
	// message snapshots. Ordinary message usage lives on its scoped node.
	protocolUsage := kind == "message_stream_complete" || kind == "conversation_complete" || kind == "response.completed" || kind == "error" || kind == "response.failed"
	if scoped && protocolUsage {
		for _, data := range [][]byte{encoded, []byte(root.Get("v").Raw)} {
			value := openAIImageUsageValue(data)
			if usage, ok := openAIUsageFromGJSON(value); ok {
				applyImageCacheUsageSnapshot(&usage, value)
				mergeImageUsageSnapshot(&e.finalUsage, &e.finalUsagePresence, usage, imageUsagePresence(value))
			}
		}
		e.rebuildBranchUsage()
	}
}

func asOpenAIImageBackendArray(value any) []any {
	items, _ := value.([]any)
	return items
}

func openAIImageBackendMessageRole(message map[string]any) string {
	author, _ := message["author"].(map[string]any)
	return firstNonEmptyString(author["role"], message["role"])
}

func (e *openAIImageBackendEvidence) registerStreamMessage(message, envelope map[string]any) {
	id, _ := message["id"].(string)
	if !openAIWebSandboxValidID(id) {
		role := openAIImageBackendMessageRole(message)
		if role == "assistant" || role == "tool" {
			e.scopeUncertain = true
		}
		e.streamMessageID = ""
		return
	}
	if openAIImageBackendMessageRole(message) == "user" && id != e.UserMessageID {
		e.scopeUncertain = true
	}
	parent := e.streamCurrentNode
	if parent == "" {
		parent = e.UserMessageID
	}
	if value, exists := envelope["parent_id"]; exists {
		parent, _ = value.(string)
	} else if value, exists := message["parent_id"]; exists {
		parent, _ = value.(string)
	}
	if previous, exists := e.streamNodes[id]; exists {
		oldRole, newRole := openAIImageBackendMessageRole(previous.message), openAIImageBackendMessageRole(message)
		_, envelopeParent := envelope["parent_id"]
		_, messageParent := message["parent_id"]
		if (envelopeParent || messageParent) && parent != previous.parent {
			e.invalidateScope()
			return
		}
		if oldRole != "" && newRole != "" && oldRole != newRole {
			e.scopeUncertain = true
			e.streamMessageID, e.streamCurrentNode = "", ""
			return
		}
		parent = previous.parent
		message = mergeOpenAIImageBackendMessage(previous.message, message)
	}
	if id == e.UserMessageID && openAIImageBackendMessageRole(message) != "user" {
		e.scopeUncertain = true
		e.streamMessageID, e.streamCurrentNode = "", ""
		return
	}
	e.streamNodes[id] = openAIImageBackendMessageState{message: message, parent: parent}
	e.streamMessageID, e.streamCurrentNode = id, id
}

func mergeOpenAIImageBackendMessage(previous, next map[string]any) map[string]any {
	for key, value := range next {
		if child, ok := value.(map[string]any); ok {
			if current, exists := previous[key].(map[string]any); exists {
				previous[key] = mergeOpenAIImageBackendMessage(current, child)
				continue
			}
		}
		previous[key] = value
	}
	return previous
}

func (e *openAIImageBackendEvidence) applyStreamPatch(operation map[string]any) {
	path, _ := operation["p"].(string)
	kind, _ := operation["o"].(string)
	if kind != "append" && kind != "add" && kind != "replace" && kind != "remove" {
		return
	}
	if path == "/current_node" {
		e.streamCurrentNode, _ = operation["v"].(string)
		return
	}
	if !strings.HasPrefix(path, "/message/") {
		return
	}
	node, exists := e.streamNodes[e.streamMessageID]
	if !exists {
		e.scopeUncertain = true
		return
	}
	segments := strings.Split(strings.TrimPrefix(path, "/message/"), "/")
	if segments[0] == "author" || segments[0] == "role" || segments[0] == "id" || segments[0] == "parent_id" {
		e.invalidateScope()
		return
	}
	if len(segments) > 16 {
		e.scopeUncertain = true
		return
	}
	switch segments[0] {
	case "content", "metadata", "usage", "channel", "recipient", "status", "end_turn":
	default:
		return
	}
	node.message = applyOpenAIImageBackendPatch(node.message, segments, kind, operation["v"]).(map[string]any)
	e.streamNodes[e.streamMessageID] = node
}

func applyOpenAIImageBackendPatch(target any, segments []string, kind string, value any) any {
	if len(segments) == 0 {
		if kind == "append" {
			switch previous := target.(type) {
			case string:
				if addition, ok := value.(string); ok {
					return previous + addition
				}
			case []any:
				if addition, ok := value.([]any); ok {
					return append(previous, addition...)
				}
			}
			return target
		}
		return value
	}
	key := strings.ReplaceAll(strings.ReplaceAll(segments[0], "~1", "/"), "~0", "~")
	if target == nil {
		target = make(map[string]any)
	}
	switch container := target.(type) {
	case map[string]any:
		if len(segments) == 1 && kind == "remove" {
			delete(container, key)
		} else {
			container[key] = applyOpenAIImageBackendPatch(container[key], segments[1:], kind, value)
		}
		return container
	case []any:
		index, err := strconv.Atoi(key)
		if key == "-" {
			index, err = len(container), nil
		}
		if err != nil || index < 0 || index > len(container) {
			return target
		}
		if len(segments) == 1 && kind == "add" {
			container = append(container, nil)
			copy(container[index+1:], container[index:])
			container[index] = value
			return container
		}
		if index >= len(container) {
			return target
		}
		if len(segments) == 1 && kind == "remove" {
			return append(container[:index], container[index+1:]...)
		}
		container[index] = applyOpenAIImageBackendPatch(container[index], segments[1:], kind, value)
		return container
	}
	return target
}

func (e *openAIImageBackendEvidence) activeMessages() []map[string]any {
	if !openAIWebSandboxValidID(e.UserMessageID) {
		return nil
	}
	var messages []map[string]any
	seen := make(map[string]bool)
	for id := e.streamCurrentNode; id != "" && len(seen) < openAIImageBackendEvidenceMaxNodes; {
		if seen[id] {
			return nil
		}
		seen[id] = true
		node, exists := e.streamNodes[id]
		if !exists {
			return nil
		}
		role := openAIImageBackendMessageRole(node.message)
		if role == "user" {
			if id != e.UserMessageID {
				return nil
			}
			for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
				messages[left], messages[right] = messages[right], messages[left]
			}
			return messages
		}
		if role == "assistant" || role == "tool" {
			messages = append(messages, node.message)
		}
		id = node.parent
	}
	return nil
}

func (e *openAIImageBackendEvidence) observeCurrentMessages() bool {
	messages := e.activeMessages()
	e.rebuildBranchUsage()
	if len(messages) == 0 {
		return false
	}
	for _, message := range messages {
		body, _ := json.Marshal(message)
		e.observeMessage(gjson.ParseBytes(body))
		e.Assets = mergeOpenAIImagePointerInfos(e.Assets, filterOpenAIImagePointerInfosByInputFileIDs(collectOpenAIImageBackendMessageAssets(message), e.InputFileIDs))
	}
	return true
}

// ScopedAssets is for delivery. Assets separately retains cumulative execution
// evidence even when the server switches the active branch or detail is invalid.
func (e *openAIImageBackendEvidence) ScopedAssets() []openAIImagePointerInfo {
	if e.scopeUncertain && !e.detailScopeVerified {
		return nil
	}
	var assets []openAIImagePointerInfo
	for _, message := range e.activeMessages() {
		assets = mergeOpenAIImagePointerInfos(assets, collectOpenAIImageBackendMessageAssets(message))
	}
	return filterOpenAIImagePointerInfosByInputFileIDs(assets, e.InputFileIDs)
}

func collectOpenAIImageBackendMessageAssets(message map[string]any) []openAIImagePointerInfo {
	role := openAIImageBackendMessageRole(message)
	id, _ := message["id"].(string)
	if !openAIWebSandboxValidID(id) || role != "assistant" && role != "tool" {
		return nil
	}
	if role == "assistant" {
		channel, _ := message["channel"].(string)
		recipient, _ := message["recipient"].(string)
		if channel != "" && channel != "final" || recipient != "" && recipient != "all" {
			return nil
		}
	}
	var assets []openAIImagePointerInfo
	var visit func(any, string)
	visit = func(value any, prompt string) {
		switch node := value.(type) {
		case []any:
			for _, child := range node {
				visit(child, prompt)
			}
		case map[string]any:
			kind := strings.ToLower(firstNonEmptyString(node["content_type"], node["type"]))
			if kind == "code" || kind == "text" || kind == "input_text" || kind == "output_text" || kind == "system_error" {
				return
			}
			prompt = firstNonEmptyString(node["revised_prompt"], node["image_gen_title"], prompt)
			item := openAIImagePointerInfo{Prompt: prompt, Pointer: firstNonEmptyString(node["asset_pointer"], node["pointer"]), DownloadURL: firstNonEmptyString(node["download_url"], node["url"], node["image_url"]), B64JSON: firstNonEmptyString(node["b64_json"], node["base64"], node["image_base64"]), MimeType: firstNonEmptyString(node["mime_type"], node["mimeType"])}
			if strings.HasPrefix(item.Pointer, "file-service://") || strings.HasPrefix(item.Pointer, "sediment://") || isLikelyOpenAIImageDownloadURL(item.DownloadURL) || normalizeOpenAIImageBase64(item.B64JSON) != "" {
				assets = append(assets, item)
			}
			for _, key := range []string{"parts", "image", "image_url", "images"} {
				visit(node[key], prompt)
			}
		}
	}
	metadata, _ := message["metadata"].(map[string]any)
	visit(message["content"], firstNonEmptyString(metadata["image_gen_title"]))
	return mergeOpenAIImagePointerInfos(nil, assets)
}

func (e *openAIImageBackendEvidence) observeToolInvoked(value bool) {
	e.ToolInvoked = &value
	if value {
		e.ToolExecuted = true
	}
}

func (e *openAIImageBackendEvidence) rebuildBranchUsage() {
	e.turnUsage, e.turnUsagePresence = OpenAIUsage{}, openAIImageUsagePresence{}
	for _, message := range e.activeMessages() {
		body, _ := json.Marshal(message)
		e.observeUsage(body)
	}
	mergeImageUsageSnapshot(&e.turnUsage, &e.turnUsagePresence, e.finalUsage, e.finalUsagePresence)
	e.publishUsage()
}

func (e *openAIImageBackendEvidence) observeUsage(data []byte) {
	value := openAIImageUsageValue(data)
	declared := imageUsagePresence(value)
	e.turnUsagePresence.invalid = e.turnUsagePresence.invalid || declared.invalid
	if parsed, ok := openAIUsageFromGJSON(value); ok {
		applyImageCacheUsageSnapshot(&parsed, value)
		mergeImageUsageSnapshot(&e.turnUsage, &e.turnUsagePresence, parsed, declared)
	}
}

func (e *openAIImageBackendEvidence) publishUsage() {
	e.Usage = addOpenAIImageUsage(e.previousTurnUsage, e.turnUsage)
	e.Usage.ImageCacheReadTokens = e.previousTurnUsage.ImageCacheReadTokens + e.turnUsage.ImageCacheReadTokens
	e.Usage.CacheCreation30mInputTokens = e.previousTurnUsage.CacheCreation30mInputTokens + e.turnUsage.CacheCreation30mInputTokens
	e.Usage.CacheCreation12hInputTokens = e.previousTurnUsage.CacheCreation12hInputTokens + e.turnUsage.CacheCreation12hInputTokens
	e.UsagePresence = e.turnUsagePresence
	if e.previousTurnUsage != (OpenAIUsage{}) {
		p := e.previousPresence
		current := &e.UsagePresence
		current.input = current.input && p.input
		current.output = current.output && p.output
		current.textInput = current.textInput && p.textInput
		current.imageInput = current.imageInput && p.imageInput
		current.imageOutput = current.imageOutput && p.imageOutput
		current.imageCacheRead = current.imageCacheRead && p.imageCacheRead
		current.cacheRead = current.cacheRead && p.cacheRead
		current.cacheWrite = current.cacheWrite && p.cacheWrite
		current.textOutput = current.textOutput && p.textOutput
		current.thinking = current.thinking && p.thinking
		current.invalid = current.invalid || p.invalid
	}
}

// A detail response must reach the exact user message that this POST sent.
// Invalid/foreign branches clear deliverable scope, not accumulated side effects.
func (e *openAIImageBackendEvidence) ObserveConversationDetail(data []byte) {
	e.recoveryObserved = true
	defer e.rebuildBranchUsage()
	e.streamCurrentNode, e.streamMessageID = "", ""
	e.detailScopeVerified = false
	if !openAIWebSandboxValidID(e.UserMessageID) || len(data) > openAIImageBackendEvidenceMaxBytes {
		e.scopeUncertain = true
		return
	}
	var root map[string]any
	if json.Unmarshal(data, &root) != nil {
		e.scopeUncertain = true
		return
	}
	if id := firstNonEmptyString(root["conversation_id"], root["id"]); id != "" && e.ConversationID != "" && id != e.ConversationID {
		e.scopeUncertain = true
		return
	}
	mapping, _ := root["mapping"].(map[string]any)
	current, _ := root["current_node"].(string)
	seen := make(map[string]bool)
	var branch []map[string]any
	matched := false
	for id := current; id != "" && len(seen) < openAIImageBackendEvidenceMaxNodes; {
		if seen[id] {
			break
		}
		seen[id] = true
		node, ok := mapping[id].(map[string]any)
		if !ok {
			break
		}
		message, _ := node["message"].(map[string]any)
		if openAIImageBackendMessageRole(message) == "user" {
			matched = message["id"] == e.UserMessageID
			break
		}
		if message != nil {
			branch = append(branch, message)
		}
		id, _ = node["parent"].(string)
	}
	if !matched {
		e.scopeUncertain = true
		return
	}
	nodes := map[string]openAIImageBackendMessageState{e.UserMessageID: {message: map[string]any{"id": e.UserMessageID, "author": map[string]any{"role": "user"}}}}
	parent := e.UserMessageID
	for i := len(branch) - 1; i >= 0; i-- {
		message := branch[i]
		id, _ := message["id"].(string)
		if !openAIWebSandboxValidID(id) || id == e.UserMessageID {
			e.scopeUncertain = true
			return
		}
		if _, duplicate := nodes[id]; duplicate {
			e.scopeUncertain = true
			return
		}
		nodes[id] = openAIImageBackendMessageState{message: message, parent: parent}
		parent = id
	}
	e.streamNodes = nodes
	e.detailScopeVerified = true
	e.streamCurrentNode, e.streamMessageID = parent, parent
	previousSource := e.observingSource
	e.observingSource = "detail"
	defer func() { e.observingSource = previousSource }()
	e.observeCurrentMessages()
}

func (e *openAIImageBackendEvidence) observeMessage(message gjson.Result) {
	role := firstNonEmptyString(message.Get("author.role").String(), message.Get("role").String())
	if role != "assistant" && role != "tool" {
		return
	}
	if id := strings.TrimSpace(message.Get("id").String()); id != "" {
		e.MessageID = id
	}
	metadata := message.Get("metadata")
	if invoked := metadata.Get("tool_invoked"); invoked.Type == gjson.True || invoked.Type == gjson.False {
		value := invoked.Bool()
		e.ToolInvoked = &value
		if value {
			e.ToolExecuted = true
		}
	}
	if message.Get("end_turn").Bool() && message.Get("status").String() == "finished_successfully" {
		e.TerminalComplete = true
	}
	e.observeExplicitError(metadata)
	e.observeExplicitError(message)
	text := extractOpenAIImageBackendTextFromContent(message.Get("content"))
	if text == "" {
		text = firstNonEmptyString(extractOpenAIImageBackendTextParts(message.Get("parts")), message.Get("text").String())
	}
	sourceTool := strings.ToLower(firstNonEmptyString(message.Get("author.name").String(), metadata.Get("tool_name").String(), metadata.Get("async_task_type").String()))
	if role == "tool" && (sourceTool == "" || sourceTool == "image_gen" || sourceTool == "image_gen.text2im") && message.Get("content.content_type").String() == "system_error" && isOpenAIImageToolCallRejection(text) {
		e.ToolCallRejected = true
		e.setError(openAIImageBackendPublicError("insufficient_quota", ""))
		e.observeReset(message.Get("content"))
		if e.QuotaReset.IsZero() {
			e.QuotaReset = openAIImageBackendRelativeReset(text, e.StartedAt)
		}
		return
	}
	name := strings.ToLower(firstNonEmptyString(message.Get("author.name").String(), message.Get("recipient").String()))
	if role == "assistant" {
		id := strings.TrimSpace(message.Get("id").String())
		if id != "" && id != e.assistantMessageID {
			e.assistantMessageID, e.assistantChannel = id, ""
		}
		if channel := message.Get("channel"); channel.Type == gjson.String {
			e.assistantChannel = channel.String()
		}
		recipient := strings.ToLower(strings.TrimSpace(message.Get("recipient").String()))
		e.assistantReplyContinuable = (e.assistantChannel == "" || e.assistantChannel == "final") && (recipient == "" || recipient == "all") && strings.TrimSpace(text) != ""
		if recipient != "" && recipient != "all" {
			e.ToolCallObserved = true
		}
	}
	if role == "assistant" && (name == "image_gen" || name == "image_gen.text2im") {
		e.ToolCallObserved = true
	}
	if role == "tool" {
		e.ToolCallObserved = true
		// Once a call was observed, no later refusal can make it replayable.
		kind := message.Get("content.content_type").String()
		if kind != "system_error" && (strings.TrimSpace(text) != "" || len(message.Get("content.parts").Array()) > 0) {
			e.ToolExecuted = true
		}
	}
	if role == "assistant" && !openAIImageBackendQuotedOrNegated(text) {
		lower := strings.ToLower(strings.TrimSpace(text))
		// Only a direct refusal, not arbitrary prose discussing policy/limits.
		refusal := strings.HasPrefix(lower, "i can't ") || strings.HasPrefix(lower, "i cannot ") || strings.HasPrefix(lower, "i’m unable ") || strings.HasPrefix(lower, "i am unable ") || strings.HasPrefix(lower, "sorry,") || strings.HasPrefix(lower, "抱歉") || strings.HasPrefix(lower, "无法") || strings.HasPrefix(lower, "you have reached") || strings.HasPrefix(lower, "you've reached") || strings.HasPrefix(lower, "you have hit") || strings.HasPrefix(lower, "you've hit") || strings.HasPrefix(lower, "你已达到") || strings.HasPrefix(lower, "您已达到") || strings.HasPrefix(lower, "已达到") || strings.HasPrefix(lower, "当前") || strings.HasPrefix(lower, "本账号") || strings.HasPrefix(lower, "该账号") || strings.HasPrefix(lower, "图片生成额度")
		if refusal && (strings.Contains(lower, "content policy") || strings.Contains(lower, "safety policy") || strings.Contains(lower, "内容政策") || strings.Contains(lower, "安全政策")) {
			e.setError(openAIImageBackendPublicError("moderation_blocked", ""))
		} else if refusal {
			candidate := openAIImageBackendPublicError("", text)
			switch candidate.Code {
			case "insufficient_quota", "rate_limit_error", "input_too_large":
				e.setError(candidate)
				if e.QuotaReset.IsZero() && candidate.Code == "insufficient_quota" {
					e.QuotaReset = openAIImageBackendRelativeReset(text, e.StartedAt)
				}
			}
		}
	}
}

func (e *openAIImageBackendEvidence) observeExplicitError(node gjson.Result) {
	if !node.IsObject() {
		return
	}
	obj := node.Get("error")
	stringField := func(value gjson.Result) string {
		if value.Type == gjson.String {
			return strings.TrimSpace(value.String())
		}
		return ""
	}
	code := firstNonEmptyString(stringField(node.Get("error_code")), stringField(node.Get("error_reason")))
	message := stringField(node.Get("error_reason"))
	if event := node.Get("type").String(); event == "error" || (event == "response.failed" && !node.Get("response.error").Exists()) {
		code = firstNonEmptyString(code, stringField(node.Get("code")), "image_generation_failed")
		message = firstNonEmptyString(message, stringField(node.Get("message")))
	}
	explicit := obj.Exists() && obj.Type != gjson.Null && obj.Type != gjson.False
	if explicit {
		if obj.IsObject() {
			code = firstNonEmptyString(stringField(obj.Get("code")), stringField(obj.Get("type")), code)
			message = firstNonEmptyString(stringField(obj.Get("message")), stringField(obj.Get("reason")), message)
			e.observeReset(obj)
		} else if obj.Type == gjson.String {
			message = obj.String()
		}
	} else if code == "" {
		return
	}
	if code == "" && strings.TrimSpace(message) == "" {
		if explicit && obj.Type != gjson.String {
			e.setError(openAIImageBackendPublicError("image_generation_failed", ""))
		}
		return
	}
	candidate := openAIImageBackendPublicError(code, message)
	e.setError(candidate)
	e.observeReset(node)
	if candidate.Code == "insufficient_quota" && e.QuotaReset.IsZero() && !openAIImageBackendQuotedOrNegated(message) {
		e.QuotaReset = openAIImageBackendRelativeReset(message, e.StartedAt)
	}
}

func (e *openAIImageBackendEvidence) setError(err *OpenAIImagesUpstreamError) {
	if e.FirstError == nil {
		e.FirstError = err
		e.firstErrorSource = e.observingSource
		e.firstErrorPhase = e.Phase
	}
}

func (e *openAIImageBackendEvidence) observeReset(node gjson.Result) {
	if e.quotaResetStructured {
		return
	}
	for _, path := range []string{"retry_after_seconds", "reset_after_seconds", "reset_in_seconds"} {
		value := node.Get(path)
		if value.Type == gjson.Number && value.Float() == float64(value.Int()) && value.Int() > 0 && value.Int() <= 24*60*60 {
			e.QuotaReset = e.StartedAt.Add(time.Duration(value.Int()) * time.Second)
			e.quotaResetStructured = true
			return
		}
	}
	for _, path := range []string{"resets_after", "reset_at", "resets_at", "reset_time"} {
		value := node.Get(path)
		if value.Type == gjson.String {
			if at, err := time.Parse(time.RFC3339Nano, value.String()); err == nil && at.After(e.StartedAt) && at.Before(e.StartedAt.Add(30*24*time.Hour)) {
				e.QuotaReset = at
				e.quotaResetStructured = true
				return
			}
		}
		if value.Type == gjson.Number {
			seconds := value.Int()
			if seconds > 1e12 {
				seconds /= 1000
			}
			at := time.Unix(seconds, 0)
			if at.After(e.StartedAt) && at.Before(e.StartedAt.Add(30*24*time.Hour)) {
				e.QuotaReset = at
				e.quotaResetStructured = true
				return
			}
		}
	}
}

func (e *openAIImageBackendEvidence) recoveryStage() bool {
	phase := strings.ToLower(e.Phase)
	return e.recoveryObserved || strings.Contains(phase, "poll") || strings.Contains(phase, "download") || strings.Contains(phase, "resolve") || strings.Contains(phase, "validation") || phase == "sandbox_detail" || phase == "format_verify"
}

func (e *openAIImageBackendEvidence) quotaFailoverAllowed() bool {
	if e.recoveryStage() || e.scopeUncertain || !e.generationNotExecuted() {
		return false
	}
	if e.firstErrorSource == "post" {
		return (e.Phase == "generate_post" || e.Phase == "continuation") && e.firstErrorPhase == e.Phase && e.Submission == openAIImageBackendRejected
	}
	return e.firstErrorSource == "stream" && e.Phase == "read_stream" && e.firstErrorPhase == "read_stream" && e.TerminalComplete && openAIWebSandboxValidID(e.UserMessageID)
}

func (e *openAIImageBackendEvidence) generationNotExecuted() bool {
	if e.recoveryStage() || e.scopeUncertain || e.streamIncomplete || e.ToolExecuted || e.ToolCallObserved || len(e.Assets) > 0 {
		return false
	}
	if e.Submission == openAIImageBackendNotStarted || e.Submission == openAIImageBackendRejected {
		return true
	}
	if !e.TerminalComplete || !openAIWebSandboxValidID(e.UserMessageID) {
		return false
	}
	return e.ToolCallRejected || (e.ToolInvoked != nil && !*e.ToolInvoked)
}

func (e *openAIImageBackendEvidence) canContinue(reply openAIImageBackendAssistantReply) bool {
	return !e.scopeUncertain && !e.streamIncomplete && len(e.activeMessages()) > 0 && e.TerminalComplete && e.FirstError == nil && !e.ToolExecuted && !e.ToolCallObserved && len(e.Assets) == 0 && e.assistantReplyContinuable && reply.MessageID == e.assistantMessageID && strings.TrimSpace(reply.Text) != "" && strings.TrimSpace(reply.MessageID) != "" && e.ConversationID != ""
}

func (e *openAIImageBackendEvidence) irreversible() bool {
	return e.recoveryStage() || (!e.generationNotExecuted() && (e.Submission == openAIImageBackendAccepted || e.Submission == openAIImageBackendPossiblyAccepted || e.ToolExecuted || len(e.Assets) > 0))
}

func openAIImageBackendPublicError(code, message string) *OpenAIImagesUpstreamError {
	lower := strings.ToLower(strings.TrimSpace(code + " " + message))
	publicCode, publicMessage, errType, status := strings.TrimSpace(code), "Image generation failed", "upstream_error", http.StatusBadGateway
	switch {
	case strings.Contains(lower, "moderation"), strings.Contains(lower, "content_policy"), strings.Contains(lower, "policy_violation"), strings.Contains(lower, "safety_violation"), strings.Contains(lower, "content policy"), strings.Contains(lower, "内容政策"):
		publicCode, publicMessage, errType, status = "moderation_blocked", "Image generation was blocked by content policy", "invalid_request_error", http.StatusBadRequest
	case strings.Contains(lower, "input_too_large"), strings.Contains(lower, "request_too_large"), strings.Contains(lower, "context_length_exceeded"), strings.Contains(lower, "maximum context length"), strings.Contains(lower, "too many tokens"), strings.Contains(lower, "input is too long"), strings.Contains(lower, "输入过大"), strings.Contains(lower, "输入过长"), strings.Contains(lower, "输入内容过长"):
		publicCode, publicMessage, errType, status = "input_too_large", "Image generation input is too large", "invalid_request_error", http.StatusBadRequest
	case openAIImageBackendAttachmentQuota(lower):
		publicCode, publicMessage, errType, status = "rate_limit_error", "Attachment upload limit reached", "rate_limit_error", http.StatusTooManyRequests
	case strings.Contains(lower, "insufficient_quota"), strings.Contains(lower, "image_generation_quota"), strings.Contains(lower, "image_gen_quota"), strings.Contains(lower, "image_gen_rate_limit"), strings.Contains(lower, "image_generation_limit"), strings.Contains(lower, "生图上限"), strings.Contains(lower, "图片生成额度"), ((strings.Contains(lower, "image") || strings.Contains(lower, "图片")) && (strings.Contains(lower, "quota") || strings.Contains(lower, "limit reached") || strings.Contains(lower, "reached your") || strings.Contains(lower, "hit your") || strings.Contains(lower, "too many") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "上限") || strings.Contains(lower, "额度耗尽") || strings.Contains(lower, "额度已用完") || (strings.Contains(lower, "limit") && (strings.Contains(lower, "reached") || strings.Contains(lower, "hit") || strings.Contains(lower, "exceeded"))))):
		publicCode, publicMessage, errType, status = "insufficient_quota", "Image generation quota reached", "insufficient_quota", http.StatusTooManyRequests
	case publicCode == "no_image_generated":
		publicMessage = "Image generation returned no image"
	case publicCode == "upstream_timeout":
		publicMessage, status = "Image generation timed out", http.StatusGatewayTimeout
	default:
		if !openAIImageBackendSafeErrorCode.MatchString(publicCode) {
			publicCode = "image_generation_failed"
		}
	}
	return &OpenAIImagesUpstreamError{StatusCode: status, ErrorType: errType, Code: publicCode, Message: publicMessage, UpstreamEndpoint: openAIImageBackendUpstreamEndpoint}
}

func openAIImageBackendAttachmentQuota(value string) bool {
	attachment := strings.Contains(value, "attachment") || strings.Contains(value, "file_upload") || strings.Contains(value, "file upload") || strings.Contains(value, "too_many_files") || strings.Contains(value, "too many files") || strings.Contains(value, "uploads") || strings.Contains(value, "附件") || strings.Contains(value, "上传文件")
	limited := strings.Contains(value, "limit") || strings.Contains(value, "quota") || strings.Contains(value, "exceeded") || strings.Contains(value, "too_many") || strings.Contains(value, "too many") || strings.Contains(value, "额度") || strings.Contains(value, "上限") || strings.Contains(value, "过多")
	return attachment && limited
}

var (
	openAIImageBackendSafeErrorCode = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,79}$`)
	openAIImageToolRejectedCall     = regexp.MustCompile(`(?im)^[ \t]*(?:error\s+(?:while\s+)?(?:calling|invoking)|(?:calling|invoking)\s+tool|(?:tool\s+)?call\s+to|调用)\s*[\x60'"(]*image_gen\.text2im(?:[\x60'"\s():]|$)`)
	openAIImageBackendResetDelay    = regexp.MustCompile(`(?i)(?:try again in|retry (?:in|after)|wait|请等待|请在)\s*(\d{1,3})\s*(hours?|hrs?|minutes?|mins?|seconds?|secs?|小时|分钟|秒)`)
)

func openAIImageBackendQuotedOrNegated(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	for _, marker := range []string{"```", "\n>", "\"chatgptagenttoolratelimitexception", "'chatgptagenttoolratelimitexception", "`chatgptagenttoolratelimitexception", "not a chatgptagenttoolratelimitexception", "no chatgptagenttoolratelimitexception", "did not", "was not", "is not", "not raised", "not triggered", "never raised", "no error", "without chatgptagenttoolratelimitexception", "does not", "didn't", "wasn't", "hypothetical", "for example", "example:", "if ", "quoted", "quotation", "没有", "并未", "并非", "不是", "未发生", "未触发", "未抛出", "未调用", "假设", "引用", "例如", "如果"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return strings.HasPrefix(lower, ">")
}

func isOpenAIImageToolCallRejection(text string) bool {
	return strings.Contains(text, "ChatGPTAgentToolRateLimitException") && !openAIImageBackendQuotedOrNegated(text) && openAIImageToolRejectedCall.MatchString(text)
}

func openAIImageBackendRelativeReset(text string, now time.Time) time.Time {
	match := openAIImageBackendResetDelay.FindStringSubmatch(text)
	if len(match) != 3 {
		return time.Time{}
	}
	amount, _ := strconv.Atoi(match[1])
	unit := time.Second
	value := strings.ToLower(match[2])
	if strings.HasPrefix(value, "h") || value == "小时" {
		unit = time.Hour
	} else if strings.HasPrefix(value, "m") || value == "分钟" {
		unit = time.Minute
	}
	delay := time.Duration(amount) * unit
	if delay <= 0 || delay > 24*time.Hour {
		return time.Time{}
	}
	return now.Add(delay)
}

// Terminal errors intentionally contain only public diagnostics. In particular,
// no failover cause is exposed after an accepted/uncertain generation POST.
func openAIImageBackendTerminalError(e *openAIImageBackendEvidence, err error) *OpenAIImagesUpstreamError {
	if e != nil && e.FirstError != nil && (err == nil || err == e.FirstError) {
		return e.FirstError
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return openAIImageBackendPublicError("upstream_timeout", "")
	}
	var public *OpenAIImagesUpstreamError
	if errors.As(err, &public) {
		copy := *public
		copy.Cause = nil
		return &copy
	}
	var status *openAIImageStatusError
	if errors.As(err, &status) {
		root := gjson.ParseBytes(status.ResponseBody)
		code := firstNonEmptyString(root.Get("error.code").String(), root.Get("error_code").String(), "image_generation_failed")
		public = openAIImageBackendPublicError(code, "")
		public.StatusCode = status.StatusCode
		if public.StatusCode < 400 {
			public.StatusCode = http.StatusBadGateway
		}
		public.ResponseHeaders = cloneHTTPHeader(status.ResponseHeaders)
		public.UpstreamRequestID = status.RequestID
		return public
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return openAIImageBackendPublicError("upstream_stream_incomplete", "")
	}
	return openAIImageBackendPublicError("image_generation_failed", "")
}

func (s *OpenAIGatewayService) classifyOpenAIImageBackendAttemptError(ctx context.Context, account *Account, e *openAIImageBackendEvidence, err error) error {
	var statusErr *openAIImageStatusError
	errors.As(err, &statusErr)
	if e.recoveryStage() || statusErr != nil && (strings.Contains(statusErr.Phase, "poll") || strings.Contains(statusErr.Phase, "download") || strings.Contains(statusErr.Phase, "resolve")) {
		return openAIImageBackendTerminalError(nil, err)
	}
	// Keep existing HTTP 429 handling for an explicitly rejected POST.
	// This exception never applies after acceptance or during recovery.
	if statusErr != nil && statusErr.StatusCode == http.StatusTooManyRequests && e.Submission == openAIImageBackendRejected && (e.Phase == "generate_post" || e.Phase == "continuation") && !e.ToolExecuted && !e.ToolCallObserved && len(e.Assets) == 0 {
		root := gjson.ParseBytes(statusErr.ResponseBody)
		code := firstNonEmptyString(root.Get("error.code").String(), root.Get("error.type").String())
		if code == "" || code == "rate_limit_exceeded" {
			return nil
		}
	}
	if e.FirstError == nil && statusErr != nil {
		root := gjson.ParseBytes(statusErr.ResponseBody)
		code := firstNonEmptyString(root.Get("error.code").String(), root.Get("error.type").String(), root.Get("error_code").String())
		message := firstNonEmptyString(root.Get("error.message").String(), root.Get("detail").String(), root.Get("error_reason").String(), statusErr.Message)
		candidate := openAIImageBackendPublicError(code, message)
		if statusErr.StatusCode == http.StatusRequestEntityTooLarge {
			candidate = openAIImageBackendPublicError("input_too_large", "")
		}
		switch candidate.Code {
		case "moderation_blocked", "input_too_large", "insufficient_quota", "rate_limit_error":
			previousSource := e.observingSource
			e.observingSource = "preflight"
			if e.Phase == "generate_post" || e.Phase == "continuation" {
				e.observingSource = "post"
			}
			e.setError(candidate)
			e.observingSource = previousSource
			e.observeReset(root.Get("error"))
			e.observeReset(root)
		}
	}
	if e.FirstError != nil && (err == e.FirstError || len(e.Assets) == 0) {
		public := e.FirstError
		if (public.Code == "insufficient_quota" || public.Code == "rate_limit_error") && e.quotaFailoverAllowed() {
			e.Submission = openAIImageBackendRejected
			reason := GatewayFailureReason("attachment_quota")
			if public.Code == "insufficient_quota" {
				reason = "image_generation_quota"
				if !e.QuotaReset.IsZero() {
					s.markOpenAIImageBackendLoginRateLimitedUntil(ctx, account, e.QuotaReset)
				} else {
					s.markOpenAIImageBackendLoginRateLimited(ctx, account)
				}
			}
			return &UpstreamFailoverError{Origin: GatewayFailureOriginUpstream, StatusCode: http.StatusTooManyRequests, Phase: e.Phase, Reason: reason, ClientMessage: public.Message, ResponseBody: openAIImagesUpstreamErrorResponseBody(public), Cause: public}
		}
		return public
	}
	if e.irreversible() {
		return openAIImageBackendTerminalError(e, err)
	}
	if statusErr != nil && e.Submission == openAIImageBackendRejected && statusErr.StatusCode != http.StatusUnauthorized && statusErr.StatusCode != http.StatusForbidden {
		root := gjson.ParseBytes(statusErr.ResponseBody)
		code := firstNonEmptyString(root.Get("error.code").String(), root.Get("error.type").String(), root.Get("error_code").String(), "image_generation_failed")
		public := openAIImageBackendPublicError(code, "")
		public.StatusCode = statusErr.StatusCode
		public.ResponseHeaders = cloneHTTPHeader(statusErr.ResponseHeaders)
		public.UpstreamRequestID = statusErr.RequestID
		// An unclassified POST rejection is not proof of image quota exhaustion.
		// Preserve it without applying account/image cooldown or replay policy.
		return public
	}
	return nil
}

// HasOpenAIWebBackendMeasuredUsage distinguishes actual tokens from a possible
// acceptance. It does not invent image counts or a billable-failure flag.
func HasOpenAIWebBackendMeasuredUsage(result *OpenAIForwardResult) bool {
	return result != nil && IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && result.Usage != (OpenAIUsage{})
}

func IsOpenAIWebBackendImageEndpoint(endpoint string) bool {
	return endpoint == openAIImageBackendUpstreamEndpoint
}
