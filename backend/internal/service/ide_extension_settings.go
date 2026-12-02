package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"

	"github.com/tidwall/gjson"
)

const (
	SettingKeyIDEExtensionEventUserAgentKeywords = "ide_extension_event_user_agent_keywords"
	SettingKeyIDEExtensionBlockUpstreamEvents    = "ide_extension_block_upstream_events"
)

var defaultIDEExtensionEventUserAgentKeywords = []string{"NarraFork"}

func ideExtensionEventKeywordsCopy(keywords []string) []string {
	result := make([]string, len(keywords))
	copy(result, keywords)
	return result
}

func defaultIDEExtensionEventKeywordsCopy() []string {
	return ideExtensionEventKeywordsCopy(defaultIDEExtensionEventUserAgentKeywords)
}

func NormalizeIDEExtensionEventUserAgentKeywords(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		keyword := strings.TrimSpace(value)
		if keyword == "" {
			continue
		}
		key := strings.ToLower(keyword)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, keyword)
	}
	return result
}

func IDEExtensionEventUserAgentAllowed(userAgent string, keywords []string) bool {
	normalizedUA := strings.ToLower(strings.TrimSpace(userAgent))
	if normalizedUA == "" || len(keywords) == 0 {
		return false
	}
	for _, keyword := range NormalizeIDEExtensionEventUserAgentKeywords(keywords) {
		if strings.Contains(normalizedUA, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

func (s *SettingService) GetIDEExtensionEventUserAgentKeywords(ctx context.Context) []string {
	if s == nil {
		return defaultIDEExtensionEventKeywordsCopy()
	}

	s.ideExtensionEventUserAgentKeywordsMu.Lock()
	defer s.ideExtensionEventUserAgentKeywordsMu.Unlock()

	if s.ideExtensionEventUserAgentKeywordsCached {
		return ideExtensionEventKeywordsCopy(s.ideExtensionEventUserAgentKeywords)
	}

	keywords := defaultIDEExtensionEventKeywordsCopy()
	if s.settingRepo != nil {
		raw, err := s.settingRepo.GetValue(ctx, SettingKeyIDEExtensionEventUserAgentKeywords)
		if err != nil {
			if !errors.Is(err, ErrSettingNotFound) {
				slog.Warn("failed to get ide extension event user agent keywords", "error", err)
				return keywords
			}
		} else if strings.TrimSpace(raw) != "" {
			var values []string
			if err := json.Unmarshal([]byte(raw), &values); err != nil {
				slog.Warn("failed to parse ide extension event user agent keywords", "error", err)
			} else {
				keywords = NormalizeIDEExtensionEventUserAgentKeywords(values)
			}
		}
	}

	s.ideExtensionEventUserAgentKeywords = ideExtensionEventKeywordsCopy(keywords)
	s.ideExtensionEventUserAgentKeywordsCached = true
	return ideExtensionEventKeywordsCopy(s.ideExtensionEventUserAgentKeywords)
}

func (s *SettingService) UpdateIDEExtensionEventUserAgentKeywords(ctx context.Context, keywords []string) ([]string, error) {
	normalized := NormalizeIDEExtensionEventUserAgentKeywords(keywords)
	if s == nil || s.settingRepo == nil {
		return normalized, nil
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}

	s.ideExtensionEventUserAgentKeywordsMu.Lock()
	if err := s.settingRepo.Set(ctx, SettingKeyIDEExtensionEventUserAgentKeywords, string(data)); err != nil {
		s.ideExtensionEventUserAgentKeywordsMu.Unlock()
		return nil, err
	}
	s.ideExtensionEventUserAgentKeywords = ideExtensionEventKeywordsCopy(normalized)
	s.ideExtensionEventUserAgentKeywordsCached = true
	s.ideExtensionEventUserAgentKeywordsMu.Unlock()

	s.triggerOnUpdate()
	return ideExtensionEventKeywordsCopy(normalized), nil
}

func (s *SettingService) ShouldSendIDEExtensionEvents(ctx context.Context, userAgent string) bool {
	if s == nil {
		return false
	}
	return IDEExtensionEventUserAgentAllowed(userAgent, s.GetIDEExtensionEventUserAgentKeywords(ctx))
}

// IsIDEExtensionUpstreamEvent identifies the actual gateway-generated extension
// events which may be filtered from upstream HTTP/WS forwarding. Lifecycle events
// (thread/turn/item) are model protocol events and must never be filtered.
func IsIDEExtensionUpstreamEvent(eventType string) bool {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "queueevent", "quotabalanceevent":
		return true
	default:
		return false
	}
}

func (s *OpenAIGatewayService) blockUpstreamIDEEvents(ctx context.Context) bool {
	return s != nil && s.settingService != nil && s.settingService.IsIDEExtensionUpstreamEventsBlocked(ctx)
}

func isUpstreamIDEEventFrame(data []byte, event string) bool {
	return IsIDEExtensionUpstreamEvent(event) || gjson.ValidBytes(data) && IsIDEExtensionUpstreamEvent(effectiveOpenAISSEEventType(data, event))
}

// Retain one bounded original frame until its type is known, including event
// declarations appearing after data. Classification never rewrites retained bytes.
// The caller retains ownership of the original response body and its Close.
type upstreamIDEEventFilter struct {
	lines           *boundedSSELineReader
	pending         []byte
	err             error
	repairDocuments bool
}

type upstreamIDEActivityReader struct {
	io.Reader
	activity func()
}

func (r *upstreamIDEActivityReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 && r.activity != nil {
		r.activity()
	}
	return n, err
}

func (s *OpenAIGatewayService) filterUpstreamIDEEvents(ctx context.Context, source io.Reader, activity func(), repairDocuments bool) io.Reader {
	if !s.blockUpstreamIDEEvents(ctx) {
		return source
	}
	return &upstreamIDEEventFilter{lines: newBoundedSSELineReader(&upstreamIDEActivityReader{Reader: source, activity: activity}, s.cfg), repairDocuments: repairDocuments}
}

func (r *upstreamIDEEventFilter) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		var original []byte
		var parser openAICompatSSEFrameParser
		var frame openAICompatSSEFrame
		for {
			line, err := r.lines.ReadLine()
			if errors.Is(err, errSSETransportLimit) {
				return 0, err
			}
			original = append(original, line...)
			text := string(bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r")))
			frame, _ = parser.AddLine(text)
			if err != nil {
				r.err = err
				if len(text) > 0 {
					frame, _ = parser.Finish()
				}
			}
			if text == "" || err != nil {
				break
			}
		}
		r.pending = filterUpstreamIDEFrame(original, frame, r.repairDocuments)
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func filterUpstreamIDEFrame(original []byte, frame openAICompatSSEFrame, repairDocuments bool) []byte {
	// Responses already repairs concatenated complete JSON documents. Preserve
	// that compatibility before filtering, so extension data cannot hide a later
	// terminal or leak after a retained document in the same corrupted frame.
	if documents, repaired := splitOpenAIConcatenatedJSONDocuments([]byte(frame.Data)); repairDocuments && repaired {
		var retained [][]byte
		for i, document := range documents {
			event := ""
			if i == 0 {
				event = frame.EventType
			}
			if !isUpstreamIDEEventFrame(document, event) {
				retained = append(retained, document)
			}
		}
		if len(retained) == len(documents) {
			return original
		}
		var output []byte
		for _, document := range retained {
			output = append(output, "event: "...)
			output = append(output, effectiveOpenAISSEEventType(document, "")...)
			output = append(output, "\ndata: "...)
			output = append(output, document...)
			output = append(output, "\n\n"...)
		}
		return output
	}
	if isUpstreamIDEEventFrame([]byte(frame.Data), frame.EventType) {
		return nil
	}
	return original
}

func (s *SettingService) IsIDEExtensionUpstreamEventsBlocked(ctx context.Context) bool {
	if s == nil {
		return true
	}
	s.ideExtensionEventUserAgentKeywordsMu.Lock()
	defer s.ideExtensionEventUserAgentKeywordsMu.Unlock()
	if s.ideExtensionBlockUpstreamEventsCached {
		return s.ideExtensionBlockUpstreamEvents
	}
	blocked := false
	if s.settingRepo != nil {
		raw, err := s.settingRepo.GetValue(ctx, SettingKeyIDEExtensionBlockUpstreamEvents)
		if err == nil {
			_ = json.Unmarshal([]byte(raw), &blocked)
		}
	}
	s.ideExtensionBlockUpstreamEvents = blocked
	s.ideExtensionBlockUpstreamEventsCached = true
	return blocked
}

func (s *SettingService) UpdateIDEExtensionUpstreamEventsBlock(ctx context.Context, blocked bool) error {
	if s == nil || s.settingRepo == nil {
		return nil
	}
	data, err := json.Marshal(blocked)
	if err != nil {
		return err
	}
	s.ideExtensionEventUserAgentKeywordsMu.Lock()
	defer s.ideExtensionEventUserAgentKeywordsMu.Unlock()
	if err := s.settingRepo.Set(ctx, SettingKeyIDEExtensionBlockUpstreamEvents, string(data)); err != nil {
		return err
	}
	s.ideExtensionBlockUpstreamEvents = blocked
	s.ideExtensionBlockUpstreamEventsCached = true
	s.triggerOnUpdate()
	return nil
}

func (s *OpenAIGatewayService) ShouldSendIDEExtensionEvents(ctx context.Context, userAgent string) bool {
	if s == nil || s.settingService == nil {
		return false
	}
	return s.settingService.ShouldSendIDEExtensionEvents(ctx, userAgent)
}
