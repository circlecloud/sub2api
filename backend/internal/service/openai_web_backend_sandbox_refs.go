package service

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	openAIWebSandboxMaxPathBytes    = 2048
	openAIWebSandboxMaxNodes        = 128
	openAIWebSandboxMaxContentBytes = 1 << 20
)

// A reference is scoped by trusted message lineage, never by a download URL.
type openAIWebSandboxReference struct {
	ConversationID string
	MessageID      string
	Path           string
}

type openAIWebSandboxNode struct {
	message map[string]any
	parent  string
	bytes   int
}

// A tracker belongs to one generation attempt. Seed it with the submitted user
// message ID when available; an unknown explicit parent always fails closed.
type openAIWebSandboxTracker struct {
	nodes          map[string]openAIWebSandboxNode
	currentNode    string
	messageID      string
	userID         string
	conversationID string
	contentBytes   int
	disabled       bool
}

func newOpenAIWebSandboxTracker(userMessageID string) *openAIWebSandboxTracker {
	t := &openAIWebSandboxTracker{nodes: make(map[string]openAIWebSandboxNode)}
	if openAIWebSandboxValidID(userMessageID) {
		t.userID, t.currentNode = userMessageID, userMessageID
		t.nodes[userMessageID] = openAIWebSandboxNode{message: map[string]any{"id": userMessageID, "author": map[string]any{"role": "user"}}}
	}
	return t
}

func openAIWebSandboxValidID(value string) bool {
	return value != "" && len(value) <= 256 && !strings.ContainsAny(value, "/\\?#%") && strings.IndexFunc(value, unicode.IsControl) < 0
}

func normalizeOpenAIWebSandboxPath(value string) (string, bool) {
	if len(value) > openAIWebSandboxMaxPathBytes {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(value), "sandbox:") {
		value = value[len("sandbox:"):]
	}
	decoded, err := url.PathUnescape(value)
	if err != nil || len(decoded) > openAIWebSandboxMaxPathBytes || !utf8.ValidString(decoded) || !strings.HasPrefix(decoded, "/mnt/data/") || strings.ContainsAny(decoded, "\\?#") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return "", false
	}
	// Reject ambiguous double encoding as well as traversal after decoding.
	if again, err := url.PathUnescape(decoded); err != nil || again != decoded {
		return "", false
	}
	for _, segment := range strings.Split(decoded[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	switch strings.ToLower(path.Ext(decoded)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff", ".zip", ".ppt", ".pptx", ".psd":
		return decoded, true
	default:
		return "", false
	}
}

// Observe accepts one raw SSE data JSON value, including v1 patch envelopes.
// It does not parse errors, charge usage, execute code, or issue network calls.
func (t *openAIWebSandboxTracker) Observe(raw []byte) {
	if t == nil || t.disabled || len(raw) == 0 {
		return
	}
	if len(raw) > openAIWebSandboxMaxContentBytes {
		t.disable()
		return
	}
	var event map[string]any
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	value, _ := event["v"].(map[string]any)
	envelope := event
	if _, ok := value["message"].(map[string]any); ok {
		envelope = value
	}
	for _, container := range []map[string]any{event, value, envelope} {
		if id, _ := container["conversation_id"].(string); openAIWebSandboxValidID(id) {
			if t.conversationID != "" && t.conversationID != id {
				t.disable()
				return
			}
			t.conversationID = id
		}
	}
	message, _ := envelope["message"].(map[string]any)
	if event["p"] == "/message" && (event["o"] == "add" || event["o"] == "replace") {
		message = value
	}
	if event["type"] == "input_message" {
		message, _ = event["input_message"].(map[string]any)
		if message == nil {
			message = value
		}
	}
	if message != nil {
		id, _ := message["id"].(string)
		author, _ := message["author"].(map[string]any)
		role, _ := author["role"].(string)
		if !openAIWebSandboxValidID(id) {
			t.messageID, t.currentNode = "", ""
			return
		}
		if role == "user" {
			if t.userID != "" && id != t.userID {
				// A different turn cannot become the current request implicitly.
				t.disable()
				return
			}
			t.userID, t.currentNode, t.messageID = id, id, ""
			t.replaceNode(id, openAIWebSandboxNode{message: map[string]any{"id": id, "author": map[string]any{"role": "user"}}})
		} else if role == "assistant" || role == "tool" {
			parent := t.currentNode
			if v, exists := envelope["parent_id"]; exists {
				parent, _ = v.(string)
			} else if v, exists := message["parent_id"]; exists {
				parent, _ = v.(string)
			}
			if previous, exists := t.nodes[id]; exists {
				parent = previous.parent
			}
			t.replaceNode(id, openAIWebSandboxNode{message: message, parent: parent})
			t.currentNode, t.messageID = id, id
		} else {
			t.messageID = ""
		}
	}
	operations := []any{event}
	if event["o"] == "patch" {
		operations, _ = event["v"].([]any)
	}
	for _, rawOperation := range operations {
		operation, _ := rawOperation.(map[string]any)
		if event["o"] == "patch" && operation["p"] == "/message" && (operation["o"] == "add" || operation["o"] == "replace") {
			encoded, _ := json.Marshal(operation)
			t.Observe(encoded)
		} else {
			t.applyPatch(operation)
		}
	}
	for _, container := range []map[string]any{event, value} {
		if current, ok := container["current_node"].(string); ok {
			t.currentNode = current
		}
	}
	if len(t.nodes) > openAIWebSandboxMaxNodes || t.contentBytes > openAIWebSandboxMaxContentBytes {
		t.disable()
	}
}

// Account for the currently retained snapshot, not retransmitted SSE traffic.
func (t *openAIWebSandboxTracker) replaceNode(id string, node openAIWebSandboxNode) {
	if t.disabled {
		return
	}
	encoded, err := json.Marshal(node.message)
	if err != nil {
		t.disable()
		return
	}
	node.bytes = len(encoded)
	t.contentBytes += node.bytes - t.nodes[id].bytes
	t.nodes[id] = node
	if t.contentBytes > openAIWebSandboxMaxContentBytes || len(t.nodes) > openAIWebSandboxMaxNodes {
		t.disable()
	}
}

func (t *openAIWebSandboxTracker) disable() {
	t.nodes = nil
	t.disabled = true
}

func (t *openAIWebSandboxTracker) applyPatch(operation map[string]any) {
	node, exists := t.nodes[t.messageID]
	patchPath, _ := operation["p"].(string)
	kind, _ := operation["o"].(string)
	if kind != "append" && kind != "add" && kind != "replace" && kind != "remove" {
		return
	}
	if patchPath == "/current_node" {
		t.currentNode, _ = operation["v"].(string)
		return
	}
	if patchPath == "/conversation_id" {
		id, _ := operation["v"].(string)
		if !openAIWebSandboxValidID(id) || t.conversationID != "" && t.conversationID != id {
			t.disable()
		} else {
			t.conversationID = id
		}
		return
	}
	if !exists || !strings.HasPrefix(patchPath, "/message/") {
		return
	}
	if patchPath == "/message/parent_id" {
		node.parent, _ = operation["v"].(string)
		t.nodes[t.messageID] = node
		return
	}
	segments := strings.Split(strings.TrimPrefix(patchPath, "/message/"), "/")
	if len(segments) > 16 {
		return
	}
	switch segments[0] {
	case "content", "channel", "recipient", "author", "status", "end_turn":
	default:
		return
	}
	openAIWebSandboxApplyPatch(node.message, segments, kind, operation["v"])
	t.replaceNode(t.messageID, node)
}

func openAIWebSandboxApplyPatch(target any, segments []string, kind string, value any) any {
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
	switch container := target.(type) {
	case map[string]any:
		if len(segments) == 1 && kind == "remove" {
			delete(container, key)
		} else {
			container[key] = openAIWebSandboxApplyPatch(container[key], segments[1:], kind, value)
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
		container[index] = openAIWebSandboxApplyPatch(container[index], segments[1:], kind, value)
		return container
	}
	return target
}

func (t *openAIWebSandboxTracker) activeMessages() []map[string]any {
	if t == nil || t.disabled {
		return nil
	}
	var messages []map[string]any
	seen := make(map[string]bool)
	for id := t.currentNode; id != "" && len(seen) < openAIWebSandboxMaxNodes; {
		if seen[id] {
			return nil
		}
		seen[id] = true
		node, exists := t.nodes[id]
		if !exists {
			return nil
		}
		author, _ := node.message["author"].(map[string]any)
		if author["role"] == "user" {
			messageID, _ := node.message["id"].(string)
			if t.userID != "" && t.userID != messageID {
				return nil
			}
			for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
				messages[left], messages[right] = messages[right], messages[left]
			}
			return messages
		}
		messages = append(messages, node.message)
		id = node.parent
	}
	return nil
}

func (t *openAIWebSandboxTracker) References(conversationID string) []openAIWebSandboxReference {
	if !openAIWebSandboxValidID(conversationID) || (t != nil && t.conversationID != "" && t.conversationID != conversationID) {
		return nil
	}
	return collectOpenAIWebSandboxReferences(t.activeMessages(), conversationID)
}

// AssistantText returns only the latest visible final assistant text in the
// current turn. Code fences are preserved for strict downstream document parsers.
func (t *openAIWebSandboxTracker) AssistantText(conversationID string) (string, string, error) {
	if t == nil || t.disabled {
		return "", "", openAIWebSandboxFailure("text_tracking_limit")
	}
	if !openAIWebSandboxValidID(conversationID) || t.conversationID != "" && t.conversationID != conversationID {
		return "", "", openAIWebSandboxFailure("invalid_reference")
	}
	messages := t.activeMessages()
	if messages == nil {
		return "", "", openAIWebSandboxFailure("unknown_active_branch")
	}
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		author, _ := message["author"].(map[string]any)
		channel, _ := message["channel"].(string)
		recipient, _ := message["recipient"].(string)
		if author["role"] != "assistant" || channel != "" && channel != "final" || recipient != "" && recipient != "all" {
			continue
		}
		content, _ := message["content"].(map[string]any)
		if content["content_type"] != "text" && content["content_type"] != "multimodal_text" {
			continue
		}
		var result strings.Builder
		if parts, ok := content["parts"].([]any); ok {
			for _, part := range parts {
				if text, ok := part.(string); ok {
					result.WriteString(text)
				}
			}
		} else if text, ok := content["text"].(string); ok {
			result.WriteString(text)
		}
		if result.Len() > openAIWebSandboxMaxContentBytes {
			return "", "", openAIWebSandboxFailure("text_tracking_limit")
		}
		if strings.TrimSpace(result.String()) != "" {
			id, _ := message["id"].(string)
			return result.String(), id, nil
		}
	}
	return "", "", openAIWebSandboxFailure("no_assistant_text")
}

// The expected user ID binds a polled document to the submitted turn. An empty
// value selects the latest user on the active branch, never all mapping nodes.
func openAIWebSandboxActiveMessages(body []byte, conversationID, userMessageID string) []map[string]any {
	if len(body) > openAIEditableFileConversationDetailMaxBytes || !openAIWebSandboxValidID(conversationID) {
		return nil
	}
	var document struct {
		ID             string `json:"id"`
		ConversationID string `json:"conversation_id"`
		CurrentNode    string `json:"current_node"`
		Mapping        map[string]struct {
			Parent  string         `json:"parent"`
			Message map[string]any `json:"message"`
		} `json:"mapping"`
	}
	if json.Unmarshal(body, &document) != nil || (document.ID != "" && document.ID != conversationID) || (document.ConversationID != "" && document.ConversationID != conversationID) {
		return nil
	}
	t := newOpenAIWebSandboxTracker(userMessageID)
	t.currentNode = document.CurrentNode
	seen := make(map[string]bool)
	for id := t.currentNode; id != "" && len(seen) < openAIWebSandboxMaxNodes; {
		if seen[id] {
			return nil
		}
		seen[id] = true
		node, ok := document.Mapping[id]
		if !ok || node.Message == nil {
			return nil
		}
		messageID, _ := node.Message["id"].(string)
		if !openAIWebSandboxValidID(messageID) {
			return nil
		}
		t.nodes[id] = openAIWebSandboxNode{message: node.Message, parent: node.Parent}
		encoded, _ := json.Marshal(node.Message)
		t.contentBytes += len(encoded)
		if t.contentBytes > openAIWebSandboxMaxContentBytes {
			return nil
		}
		author, _ := node.Message["author"].(map[string]any)
		if author["role"] == "user" {
			return t.activeMessages()
		}
		id = node.Parent
	}
	return nil
}

func extractOpenAIWebSandboxReferences(body []byte, conversationID, userMessageID string) []openAIWebSandboxReference {
	return collectOpenAIWebSandboxReferences(openAIWebSandboxActiveMessages(body, conversationID, userMessageID), conversationID)
}

var openAIWebSandboxLinkPattern = regexp.MustCompile(`(?i)sandbox:(/mnt/data/[^\s<>"'` + "`" + `)\]}]+)`)

func collectOpenAIWebSandboxReferences(messages []map[string]any, conversationID string) []openAIWebSandboxReference {
	var result []openAIWebSandboxReference
	positions := make(map[string]int)
	for _, message := range messages {
		content, ok := openAIWebSandboxVisibleContent(message)
		if !ok {
			continue
		}
		id, _ := message["id"].(string)
		if !openAIWebSandboxValidID(id) {
			continue
		}
		paths := make(map[string]bool)
		for _, text := range openAIWebSandboxContentStrings(content, 0) {
			if content["content_type"] != "code" {
				text = openAIWebSandboxVisibleText(text)
			}
			for _, match := range openAIWebSandboxLinkPattern.FindAllStringSubmatch(text, -1) {
				if p, valid := normalizeOpenAIWebSandboxPath(match[1]); valid {
					paths[p] = true
				}
			}
		}
		ordered := make([]string, 0, len(paths))
		for p := range paths {
			ordered = append(ordered, p)
		}
		sort.Strings(ordered)
		for _, p := range ordered {
			reference := openAIWebSandboxReference{ConversationID: conversationID, MessageID: id, Path: p}
			if index, exists := positions[p]; exists {
				result[index] = reference
			} else {
				positions[p] = len(result)
				result = append(result, reference)
			}
		}
	}
	return result
}

func openAIWebSandboxVisibleContent(message map[string]any) (map[string]any, bool) {
	author, _ := message["author"].(map[string]any)
	role, _ := author["role"].(string)
	channel, _ := message["channel"].(string)
	recipient, _ := message["recipient"].(string)
	content, _ := message["content"].(map[string]any)
	if (role != "assistant" && role != "tool") || (channel != "" && channel != "final" && channel != "commentary") || (recipient != "" && recipient != "all") {
		return nil, false
	}
	switch content["content_type"] {
	case "text", "multimodal_text", "execution_output":
		return content, true
	case "code":
		language, _ := content["language"].(string)
		return content, role == "assistant" && (channel == "final" || channel == "") && openAIWebSandboxDisplayLanguage(language)
	default:
		return nil, false
	}
}

func openAIWebSandboxDisplayLanguage(language string) bool {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "html", "javascript", "js", "jsx", "tsx", "typescript":
		return true
	default:
		return false
	}
}

func openAIWebSandboxContentStrings(value any, depth int) []string {
	if depth > 12 {
		return nil
	}
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		var result []string
		for i, item := range v {
			if i >= 256 {
				break
			}
			result = append(result, openAIWebSandboxContentStrings(item, depth+1)...)
		}
		return result
	case map[string]any:
		var result []string
		for _, key := range []string{"parts", "text", "url", "content"} {
			result = append(result, openAIWebSandboxContentStrings(v[key], depth+1)...)
		}
		return result
	}
	return nil
}

func openAIWebSandboxVisibleText(text string) string {
	var visible strings.Builder
	inFence, allowed := false, false
	inlineTicks := 0
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			if inFence {
				inFence = false
			} else {
				inFence = true
				allowed = openAIWebSandboxDisplayLanguage(strings.TrimSpace(trimmed[3:]))
			}
			continue
		}
		if inFence && allowed {
			visible.WriteString(line)
			visible.WriteByte('\n')
		} else if !inFence {
			for cursor := 0; cursor < len(line); {
				if line[cursor] == '`' {
					end := cursor + 1
					for end < len(line) && line[end] == '`' {
						end++
					}
					count := end - cursor
					if inlineTicks == 0 {
						inlineTicks = count
					} else if inlineTicks == count {
						inlineTicks = 0
					}
					cursor = end
					continue
				}
				if inlineTicks == 0 {
					visible.WriteByte(line[cursor])
				}
				cursor++
			}
			visible.WriteByte('\n')
		}
	}
	return visible.String()
}
