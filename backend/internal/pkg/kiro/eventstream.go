package kiro

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
)

type EventType string

const (
	EventTypeTextDelta     EventType = "text_delta"
	EventTypeThinkingDelta EventType = "thinking_delta"
	EventTypeToolUseStart  EventType = "tool_use_start"
	EventTypeToolUse       EventType = "tool_use"
	EventTypeUsage         EventType = "usage"
	EventTypeMetering      EventType = "metering"
	EventTypeContextUsage  EventType = "context_usage"

	maxEventStreamFrameLength   = 24 * 1024 * 1024
	maxEventStreamHeadersLength = 128 * 1024
)

type KiroEvent struct {
	Type EventType `json:"type"`
	Text string    `json:"text,omitempty"`
	// Signature and RedactedContent are only set on EventTypeThinkingDelta.
	Signature              string       `json:"signature,omitempty"`
	RedactedContent        string       `json:"redactedContent,omitempty"`
	ToolUse                *KiroToolUse `json:"toolUse,omitempty"`
	Usage                  *Usage       `json:"usage,omitempty"`
	MeteringUsage          *float64     `json:"meteringUsage,omitempty"`
	ContextUsagePercentage *float64     `json:"contextUsagePercentage,omitempty"`
}

type ResponseEvent = KiroEvent

type Usage struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
}

type EventStreamMessageError struct {
	MessageType string
	Code        string
	Message     string
	Payload     string
}

func (e *EventStreamMessageError) Error() string {
	if e == nil {
		return "kiro event stream message error"
	}
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("kiro event stream %s %s: %s", e.MessageType, e.Code, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("kiro event stream %s %s", e.MessageType, e.Code)
	}
	if e.Message != "" {
		return fmt.Sprintf("kiro event stream %s: %s", e.MessageType, e.Message)
	}
	return fmt.Sprintf("kiro event stream %s", e.MessageType)
}

type eventStreamHeaders struct {
	MessageType   string
	EventType     string
	ExceptionType string
	ErrorCode     string
}

type EventStreamDecoder struct {
	r           io.Reader
	pending     []KiroEvent
	currentTool *toolUseState
	done        bool
}

func NewEventStreamDecoder(r io.Reader) *EventStreamDecoder {
	return &EventStreamDecoder{r: r}
}

func DecodeEventStream(r io.Reader) ([]KiroEvent, error) {
	decoder := NewEventStreamDecoder(r)
	events := make([]KiroEvent, 0)
	for {
		event, err := decoder.Next()
		if err == io.EOF {
			return events, nil
		}
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
}

func (d *EventStreamDecoder) Next() (KiroEvent, error) {
	for len(d.pending) == 0 {
		if d.done {
			return KiroEvent{}, io.EOF
		}
		if err := d.readFrame(); err != nil {
			if err == io.EOF {
				d.done = true
				if d.currentTool != nil {
					if err := d.finishCurrentTool(); err != nil {
						return KiroEvent{}, err
					}
					if len(d.pending) > 0 {
						break
					}
				}
			}
			return KiroEvent{}, err
		}
	}

	event := d.pending[0]
	d.pending = d.pending[1:]
	return event, nil
}

func (d *EventStreamDecoder) readFrame() error {
	prelude := make([]byte, 12)
	if _, err := io.ReadFull(d.r, prelude); err != nil {
		if err == io.EOF {
			return io.EOF
		}
		if err == io.ErrUnexpectedEOF {
			return fmt.Errorf("truncated event stream prelude: %w", err)
		}
		return err
	}
	totalLength := int(binary.BigEndian.Uint32(prelude[0:4]))
	headersLength := int(binary.BigEndian.Uint32(prelude[4:8]))
	if totalLength < 16 {
		return fmt.Errorf("invalid event stream frame length %d", totalLength)
	}
	if totalLength > maxEventStreamFrameLength {
		return fmt.Errorf("event stream frame length %d exceeds maximum %d", totalLength, maxEventStreamFrameLength)
	}
	payloadAreaLength := totalLength - 16
	if headersLength > maxEventStreamHeadersLength {
		return fmt.Errorf("event stream headers length %d exceeds maximum %d", headersLength, maxEventStreamHeadersLength)
	}
	if headersLength > payloadAreaLength {
		return fmt.Errorf("invalid event stream headers length %d for frame length %d", headersLength, totalLength)
	}
	if actual, expected := crc32.ChecksumIEEE(prelude[:8]), binary.BigEndian.Uint32(prelude[8:12]); actual != expected {
		return fmt.Errorf("event stream prelude CRC mismatch: got %08x want %08x", actual, expected)
	}
	remainingLength := totalLength - 12
	remaining := make([]byte, remainingLength)
	if _, err := io.ReadFull(d.r, remaining); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return fmt.Errorf("truncated event stream frame: %w", err)
		}
		return err
	}

	frame := make([]byte, 0, len(prelude)+len(remaining))
	frame = append(frame, prelude...)
	frame = append(frame, remaining...)
	if actual, expected := crc32.ChecksumIEEE(frame[:len(frame)-4]), binary.BigEndian.Uint32(frame[len(frame)-4:]); actual != expected {
		return fmt.Errorf("event stream message CRC mismatch: got %08x want %08x", actual, expected)
	}

	headers := extractEventStreamHeaders(remaining[:headersLength])
	payload := remaining[headersLength : len(remaining)-4]
	switch headers.MessageType {
	case "exception":
		return newEventStreamMessageError(headers.MessageType, headers.ExceptionType, payload)
	case "error":
		return newEventStreamMessageError(headers.MessageType, headers.ErrorCode, payload)
	}
	if len(payload) == 0 {
		return nil
	}
	return d.handleEvent(headers.EventType, payload)
}

func (d *EventStreamDecoder) handleEvent(eventType string, payload []byte) error {
	switch eventType {
	case "assistantResponseEvent":
		var event struct {
			Content string `json:"content"`
			Text    string `json:"text"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			return err
		}
		text := event.Content
		if text == "" {
			text = event.Text
		}
		if text != "" {
			d.pending = append(d.pending, KiroEvent{Type: EventTypeTextDelta, Text: text})
		}
	case "reasoningContentEvent":
		frame, err := parseReasoningFrame(payload)
		if err != nil {
			return err
		}
		if frame.Text != "" || frame.Signature != "" || frame.RedactedContent != "" {
			d.pending = append(d.pending, frame)
		}
	case "toolUseEvent":
		return d.handleToolUse(payload)
	case "messageMetadataEvent", "metadataEvent":
		usage, err := parseUsage(payload)
		if err != nil {
			return err
		}
		if usage != nil {
			d.pending = append(d.pending, KiroEvent{Type: EventTypeUsage, Usage: usage})
		}
	case "meteringEvent":
		usage, err := parseMeteringUsage(payload)
		if err != nil {
			return err
		}
		if usage != nil {
			d.pending = append(d.pending, KiroEvent{Type: EventTypeMetering, MeteringUsage: usage})
		}
	case "contextUsageEvent":
		percentage, err := parseContextUsagePercentage(payload)
		if err != nil {
			return err
		}
		d.pending = append(d.pending, KiroEvent{Type: EventTypeContextUsage, ContextUsagePercentage: &percentage})
	}
	return nil
}

type reasoningFrameFields struct {
	Text               string `json:"text"`
	Content            string `json:"content"`
	Signature          string `json:"signature"`
	ReasoningSignature string `json:"reasoningSignature"`
	RedactedContent    string `json:"redactedContent"`
	RedactedSnake      string `json:"redacted_content"`
}

func (f reasoningFrameFields) event() KiroEvent {
	return KiroEvent{
		Type:            EventTypeThinkingDelta,
		Text:            firstNonEmptyString(f.Text, f.Content),
		Signature:       firstNonEmptyString(f.Signature, f.ReasoningSignature),
		RedactedContent: firstNonEmptyString(f.RedactedContent, f.RedactedSnake),
	}
}

// parseReasoningFrame accepts both the bare reasoningContentEvent payload and
// the form wrapped in {"reasoningContentEvent": {...}}.
func parseReasoningFrame(payload []byte) (KiroEvent, error) {
	var direct reasoningFrameFields
	if err := json.Unmarshal(payload, &direct); err != nil {
		return KiroEvent{}, err
	}
	if event := direct.event(); event.Text != "" || event.Signature != "" || event.RedactedContent != "" {
		return event, nil
	}
	var wrapped struct {
		ReasoningContentEvent reasoningFrameFields `json:"reasoningContentEvent"`
	}
	if err := json.Unmarshal(payload, &wrapped); err != nil {
		return KiroEvent{}, err
	}
	return wrapped.ReasoningContentEvent.event(), nil
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

type toolUseState struct {
	ToolUseID   string
	Name        string
	InputBuffer strings.Builder
}

func (d *EventStreamDecoder) handleToolUse(payload []byte) error {
	var event struct {
		ToolUseID string          `json:"toolUseId"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		Stop      bool            `json:"stop"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return err
	}

	startedTool := false
	if event.ToolUseID != "" || event.Name != "" {
		if d.currentTool != nil && event.ToolUseID != "" && event.ToolUseID != d.currentTool.ToolUseID {
			if err := d.finishCurrentTool(); err != nil {
				return err
			}
		}
		if d.currentTool == nil {
			d.currentTool = &toolUseState{}
			startedTool = true
		}
		if event.ToolUseID != "" {
			d.currentTool.ToolUseID = event.ToolUseID
		}
		if event.Name != "" {
			d.currentTool.Name = event.Name
		}
		if startedTool {
			d.pending = append(d.pending, KiroEvent{Type: EventTypeToolUseStart, ToolUse: &KiroToolUse{
				ToolUseID: d.currentTool.ToolUseID,
				Name:      d.currentTool.Name,
			}})
		}
	}

	if d.currentTool != nil && len(event.Input) > 0 && string(event.Input) != "null" {
		var fragment string
		if err := json.Unmarshal(event.Input, &fragment); err == nil {
			d.currentTool.InputBuffer.WriteString(fragment)
		} else {
			d.currentTool.InputBuffer.Reset()
			d.currentTool.InputBuffer.Write(event.Input)
		}
	}

	if event.Stop && d.currentTool != nil {
		return d.finishCurrentTool()
	}
	return nil
}

func (d *EventStreamDecoder) finishCurrentTool() error {
	state := d.currentTool
	if state == nil {
		return nil
	}
	d.currentTool = nil
	input := map[string]any{}
	if state.InputBuffer.Len() > 0 {
		if err := json.Unmarshal([]byte(state.InputBuffer.String()), &input); err != nil {
			return fmt.Errorf("invalid tool input JSON for %q: %w", state.ToolUseID, err)
		}
		if input == nil {
			input = map[string]any{}
		}
	}
	d.pending = append(d.pending, KiroEvent{Type: EventTypeToolUse, ToolUse: &KiroToolUse{
		ToolUseID: state.ToolUseID,
		Name:      state.Name,
		Input:     input,
	}})
	return nil
}

func parseContextUsagePercentage(payload []byte) (float64, error) {
	var event struct {
		ContextUsagePercentage float64 `json:"contextUsagePercentage"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return 0, err
	}
	return event.ContextUsagePercentage, nil
}

func parseMeteringUsage(payload []byte) (*float64, error) {
	var event struct {
		Usage *float64 `json:"usage"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	return event.Usage, nil
}

func parseUsage(payload []byte) (*Usage, error) {
	var event struct {
		TokenUsage map[string]float64 `json:"tokenUsage"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	if len(event.TokenUsage) == 0 {
		return nil, nil
	}
	input := int(event.TokenUsage["inputTokens"])
	if input == 0 {
		input = int(event.TokenUsage["uncachedInputTokens"] + event.TokenUsage["cacheReadInputTokens"] + event.TokenUsage["cacheWriteInputTokens"])
	}
	return &Usage{
		InputTokens:  input,
		OutputTokens: int(event.TokenUsage["outputTokens"]),
	}, nil
}

func extractEventStreamHeaders(headers []byte) eventStreamHeaders {
	result := eventStreamHeaders{}
	offset := 0
	for offset < len(headers) {
		nameLen := int(headers[offset])
		offset++
		if offset+nameLen > len(headers) {
			return result
		}
		name := string(headers[offset : offset+nameLen])
		offset += nameLen
		if offset >= len(headers) {
			return result
		}
		valueType := headers[offset]
		offset++
		switch valueType {
		case 7:
			if offset+2 > len(headers) {
				return result
			}
			valueLen := int(binary.BigEndian.Uint16(headers[offset : offset+2]))
			offset += 2
			if offset+valueLen > len(headers) {
				return result
			}
			value := string(headers[offset : offset+valueLen])
			offset += valueLen
			switch name {
			case ":message-type":
				result.MessageType = value
			case ":event-type":
				result.EventType = value
			case ":exception-type":
				result.ExceptionType = value
			case ":error-code":
				result.ErrorCode = value
			}
		case 0, 1:
		case 2:
			offset++
		case 3:
			offset += 2
		case 4:
			offset += 4
		case 5, 8:
			offset += 8
		case 6:
			if offset+2 > len(headers) {
				return result
			}
			valueLen := int(binary.BigEndian.Uint16(headers[offset : offset+2]))
			offset += 2 + valueLen
		case 9:
			offset += 16
		default:
			return result
		}
		if offset > len(headers) {
			return result
		}
	}
	return result
}

func newEventStreamMessageError(messageType string, code string, payload []byte) *EventStreamMessageError {
	payloadText := strings.TrimSpace(string(payload))
	streamErr := &EventStreamMessageError{
		MessageType: strings.TrimSpace(messageType),
		Code:        strings.TrimSpace(code),
		Payload:     payloadText,
	}
	if payloadText == "" {
		return streamErr
	}
	var parsed struct {
		Message string `json:"message"`
		Upper   string `json:"Message"`
		Error   struct {
			Message string `json:"message"`
			Upper   string `json:"Message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &parsed); err == nil {
		switch {
		case strings.TrimSpace(parsed.Message) != "":
			streamErr.Message = strings.TrimSpace(parsed.Message)
		case strings.TrimSpace(parsed.Upper) != "":
			streamErr.Message = strings.TrimSpace(parsed.Upper)
		case strings.TrimSpace(parsed.Error.Message) != "":
			streamErr.Message = strings.TrimSpace(parsed.Error.Message)
		case strings.TrimSpace(parsed.Error.Upper) != "":
			streamErr.Message = strings.TrimSpace(parsed.Error.Upper)
		}
	}
	if streamErr.Message == "" {
		streamErr.Message = payloadText
	}
	return streamErr
}
