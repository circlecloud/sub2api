package kiro

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"strings"
	"testing"
)

func eventStreamFrame(t *testing.T, eventType string, payload any) []byte {
	t.Helper()
	return eventStreamFrameWithHeaders(t, []eventStreamTestHeader{{name: ":event-type", value: eventType}}, payload)
}

type eventStreamTestHeader struct {
	name  string
	value string
}

func eventStreamFrameWithHeaders(t *testing.T, headers []eventStreamTestHeader, payload any) []byte {
	t.Helper()
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var headerBytes bytes.Buffer
	for _, header := range headers {
		writeEventStreamStringHeader(t, &headerBytes, header.name, header.value)
	}

	totalLength := uint32(12 + headerBytes.Len() + len(payloadBytes) + 4)
	var frame bytes.Buffer
	_ = binary.Write(&frame, binary.BigEndian, totalLength)
	_ = binary.Write(&frame, binary.BigEndian, uint32(headerBytes.Len()))
	prelude := frame.Bytes()
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(prelude[:8]))
	frame.Write(headerBytes.Bytes())
	frame.Write(payloadBytes)
	withoutMessageCRC := frame.Bytes()
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(withoutMessageCRC))
	return frame.Bytes()
}

func writeEventStreamStringHeader(t *testing.T, headers *bytes.Buffer, name string, value string) {
	t.Helper()
	if len(name) > 255 {
		t.Fatalf("header name %q too long", name)
	}
	headers.WriteByte(byte(len(name)))
	headers.WriteString(name)
	headers.WriteByte(7) // string
	_ = binary.Write(headers, binary.BigEndian, uint16(len(value)))
	headers.WriteString(value)
}

func TestDecodeEventStreamParsesDeltasToolUseAndUsage(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "hello"}))
	stream.Write(eventStreamFrame(t, "reasoningContentEvent", map[string]any{"text": "thinking"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"toolUseId": "toolu_1", "name": "read_file", "input": "{\"path\":"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"input": "\"go.mod\"}"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"stop": true}))
	stream.Write(eventStreamFrame(t, "messageMetadataEvent", map[string]any{"tokenUsage": map[string]any{"uncachedInputTokens": 10, "cacheReadInputTokens": 2, "cacheWriteInputTokens": 3, "outputTokens": 5}}))

	events, err := DecodeEventStream(bytes.NewReader(stream.Bytes()))
	if err != nil {
		t.Fatalf("DecodeEventStream returned error: %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("events length = %d, want 5: %+v", len(events), events)
	}
	if events[0].Type != EventTypeTextDelta || events[0].Text != "hello" {
		t.Fatalf("unexpected text event: %+v", events[0])
	}
	if events[1].Type != EventTypeThinkingDelta || events[1].Text != "thinking" {
		t.Fatalf("unexpected thinking event: %+v", events[1])
	}
	if events[2].Type != EventTypeToolUseStart || events[2].ToolUse == nil {
		t.Fatalf("unexpected tool start event: %+v", events[2])
	}
	if events[2].ToolUse.ToolUseID != "toolu_1" || events[2].ToolUse.Name != "read_file" {
		t.Fatalf("unexpected tool start: %+v", events[2].ToolUse)
	}
	if events[3].Type != EventTypeToolUse || events[3].ToolUse == nil {
		t.Fatalf("unexpected tool event: %+v", events[3])
	}
	if events[3].ToolUse.ToolUseID != "toolu_1" || events[3].ToolUse.Name != "read_file" || events[3].ToolUse.Input["path"] != "go.mod" {
		t.Fatalf("unexpected tool use: %+v", events[3].ToolUse)
	}
	if events[4].Type != EventTypeUsage || events[4].Usage == nil || events[4].Usage.InputTokens != 15 || events[4].Usage.OutputTokens != 5 {
		t.Fatalf("unexpected usage event: %+v", events[4])
	}
}

func TestEventStreamDecoderEmitsToolUseStartBeforeToolInputCompletes(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"toolUseId": "toolu_1", "name": "Bash", "input": "{\"command\":"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"input": "\"df -h\"}"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"stop": true}))

	decoder := NewEventStreamDecoder(bytes.NewReader(stream.Bytes()))
	first, err := decoder.Next()
	if err != nil {
		t.Fatalf("decoder.Next returned error: %v", err)
	}
	if first.Type != EventType("tool_use_start") {
		t.Fatalf("first event type = %q, want tool_use_start", first.Type)
	}
	if first.ToolUse == nil || first.ToolUse.ToolUseID != "toolu_1" || first.ToolUse.Name != "Bash" {
		t.Fatalf("unexpected tool start event: %+v", first)
	}

	second, err := decoder.Next()
	if err != nil {
		t.Fatalf("decoder.Next returned second error: %v", err)
	}
	if second.Type != EventTypeToolUse || second.ToolUse == nil {
		t.Fatalf("second event = %+v, want completed tool_use", second)
	}
	if second.ToolUse.Input["command"] != "df -h" {
		t.Fatalf("completed tool input = %+v, want command df -h", second.ToolUse.Input)
	}
}

func TestDecodeEventStreamParsesMeteringUsage(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "meteringEvent", map[string]any{"usage": 2.5}))

	events, err := DecodeEventStream(bytes.NewReader(stream.Bytes()))
	if err != nil {
		t.Fatalf("DecodeEventStream returned error: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events len = %d, want 1", len(events))
	}
	if events[0].Type != EventTypeMetering || events[0].MeteringUsage == nil || *events[0].MeteringUsage != 2.5 {
		t.Fatalf("metering usage event mismatch: %+v", events[0])
	}
}

func TestDecodeEventStreamParsesContextUsage(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "contextUsageEvent", map[string]any{"contextUsagePercentage": 100}))

	events, err := DecodeEventStream(bytes.NewReader(stream.Bytes()))
	if err != nil {
		t.Fatalf("DecodeEventStream returned error: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events length = %d, want 1: %+v", len(events), events)
	}
	if events[0].Type != EventTypeContextUsage || events[0].ContextUsagePercentage == nil || *events[0].ContextUsagePercentage != 100 {
		t.Fatalf("unexpected context usage event: %+v", events[0])
	}
}

func TestEventStreamDecoderAcceptsValidCRCFrame(t *testing.T) {
	frame := eventStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "crc ok"})

	events, err := DecodeEventStream(bytes.NewReader(frame))
	if err != nil {
		t.Fatalf("DecodeEventStream returned error: %v", err)
	}
	if len(events) != 1 || events[0].Type != EventTypeTextDelta || events[0].Text != "crc ok" {
		t.Fatalf("unexpected events: %+v", events)
	}
}

func TestEventStreamDecoderRejectsPreludeCRCMismatch(t *testing.T) {
	frame := eventStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "bad prelude crc"})
	frame[11] ^= 0xff

	_, err := DecodeEventStream(bytes.NewReader(frame))
	if err == nil {
		t.Fatalf("DecodeEventStream returned nil error, want prelude CRC error")
	}
	if !strings.Contains(err.Error(), "prelude CRC") {
		t.Fatalf("DecodeEventStream error = %v, want prelude CRC error", err)
	}
}

func TestEventStreamDecoderRejectsMessageCRCMismatch(t *testing.T) {
	frame := eventStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "bad message crc"})
	frame[len(frame)-1] ^= 0xff

	_, err := DecodeEventStream(bytes.NewReader(frame))
	if err == nil {
		t.Fatalf("DecodeEventStream returned nil error, want message CRC error")
	}
	if !strings.Contains(err.Error(), "message CRC") {
		t.Fatalf("DecodeEventStream error = %v, want message CRC error", err)
	}
}

func TestEventStreamDecoderReturnsExceptionFrameError(t *testing.T) {
	frame := eventStreamFrameWithHeaders(t, []eventStreamTestHeader{
		{name: ":message-type", value: "exception"},
		{name: ":exception-type", value: "ThrottlingException"},
	}, map[string]any{"message": "rate limited by upstream"})

	_, err := DecodeEventStream(bytes.NewReader(frame))
	if err == nil {
		t.Fatalf("DecodeEventStream returned nil error, want exception frame error")
	}
	var streamErr *EventStreamMessageError
	if !errors.As(err, &streamErr) {
		t.Fatalf("DecodeEventStream error = %T %v, want EventStreamMessageError", err, err)
	}
	if streamErr.MessageType != "exception" || streamErr.Code != "ThrottlingException" || !strings.Contains(streamErr.Message, "rate limited by upstream") {
		t.Fatalf("unexpected EventStreamMessageError: %+v", streamErr)
	}
}

func TestEventStreamDecoderReturnsErrorFrameError(t *testing.T) {
	frame := eventStreamFrameWithHeaders(t, []eventStreamTestHeader{
		{name: ":message-type", value: "error"},
		{name: ":error-code", value: "InternalFailure"},
	}, map[string]any{"message": "internal upstream error"})

	_, err := DecodeEventStream(bytes.NewReader(frame))
	if err == nil {
		t.Fatalf("DecodeEventStream returned nil error, want error frame error")
	}
	var streamErr *EventStreamMessageError
	if !errors.As(err, &streamErr) {
		t.Fatalf("DecodeEventStream error = %T %v, want EventStreamMessageError", err, err)
	}
	if streamErr.MessageType != "error" || streamErr.Code != "InternalFailure" || !strings.Contains(streamErr.Message, "internal upstream error") {
		t.Fatalf("unexpected EventStreamMessageError: %+v", streamErr)
	}
}

func TestEventStreamDecoderRejectsOversizedTotalLength(t *testing.T) {
	var stream bytes.Buffer
	_ = binary.Write(&stream, binary.BigEndian, uint32(maxEventStreamFrameLength+1))
	_ = binary.Write(&stream, binary.BigEndian, uint32(0))
	_ = binary.Write(&stream, binary.BigEndian, uint32(0))

	_, err := DecodeEventStream(bytes.NewReader(stream.Bytes()))
	if err == nil {
		t.Fatalf("DecodeEventStream returned nil error, want oversized frame error")
	}
	if !strings.Contains(err.Error(), "exceeds maximum") {
		t.Fatalf("DecodeEventStream error = %v, want maximum length error", err)
	}
}

func TestEventStreamDecoderRejectsInvalidHeadersLength(t *testing.T) {
	tests := []struct {
		name          string
		totalLength   uint32
		headersLength uint32
	}{
		{
			name:          "headers exceed frame payload area",
			totalLength:   16,
			headersLength: 1,
		},
		{
			name:          "headers exceed maximum",
			totalLength:   uint32(maxEventStreamFrameLength),
			headersLength: uint32(maxEventStreamHeadersLength + 1),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stream bytes.Buffer
			_ = binary.Write(&stream, binary.BigEndian, tt.totalLength)
			_ = binary.Write(&stream, binary.BigEndian, tt.headersLength)
			_ = binary.Write(&stream, binary.BigEndian, uint32(0))

			_, err := DecodeEventStream(bytes.NewReader(stream.Bytes()))
			if err == nil {
				t.Fatalf("DecodeEventStream returned nil error, want headers length error")
			}
			if !strings.Contains(err.Error(), "headers length") {
				t.Fatalf("DecodeEventStream error = %v, want headers length error", err)
			}
		})
	}
}

func TestEventStreamDecoderNextReturnsEOF(t *testing.T) {
	decoder := NewEventStreamDecoder(bytes.NewReader(nil))
	_, err := decoder.Next()
	if err != io.EOF {
		t.Fatalf("Next error = %v, want io.EOF", err)
	}
}

func TestEventStreamDecoderRejectsTruncatedPreludeAfterEvent(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "hello"}))
	stream.Write([]byte{0, 0, 0, 24})

	decoder := NewEventStreamDecoder(bytes.NewReader(stream.Bytes()))
	event, err := decoder.Next()
	if err != nil {
		t.Fatalf("first Next returned error: %v", err)
	}
	if event.Type != EventTypeTextDelta || event.Text != "hello" {
		t.Fatalf("unexpected first event: %+v", event)
	}

	_, err = decoder.Next()
	if err == nil || err == io.EOF {
		t.Fatalf("second Next error = %v, want truncated frame parse error", err)
	}
	if !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("second Next error = %v, want truncated frame error", err)
	}
}

func TestEventStreamDecoderRejectsTruncatedFrameBody(t *testing.T) {
	frame := eventStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "hello"})

	for _, truncated := range [][]byte{frame[:12], frame[:len(frame)-2]} {
		_, err := DecodeEventStream(bytes.NewReader(truncated))
		if err == nil || err == io.EOF {
			t.Fatalf("DecodeEventStream error = %v, want truncated frame parse error", err)
		}
		if !strings.Contains(err.Error(), "truncated") {
			t.Fatalf("DecodeEventStream error = %v, want truncated frame error", err)
		}
	}
}

func TestEventStreamDecoderRejectsInvalidAccumulatedToolInput(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"toolUseId": "toolu_bad", "name": "lookup", "input": "{\"query\":"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"input": "not-json}"}))
	stream.Write(eventStreamFrame(t, "toolUseEvent", map[string]any{"stop": true}))

	_, err := DecodeEventStream(bytes.NewReader(stream.Bytes()))
	if err == nil {
		t.Fatalf("DecodeEventStream returned nil error, want invalid tool input error")
	}
	if !strings.Contains(err.Error(), "tool input") {
		t.Fatalf("DecodeEventStream error = %v, want tool input error", err)
	}
}
