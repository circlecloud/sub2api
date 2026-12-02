package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type openAIImageTestSSEEvent struct {
	Name string
	Data string
}

func requireOpenAIImageReasoningDeltaOfficialFields(t *testing.T, event openAIImageTestSSEEvent) {
	t.Helper()
	require.Equal(t, "response.reasoning_summary_text.delta", event.Name)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(event.Data), &payload))
	fields := make([]string, 0, len(payload))
	for field := range payload {
		fields = append(fields, field)
	}
	require.ElementsMatch(t, []string{"type", "item_id", "output_index", "summary_index", "delta"}, fields)
}

func findOpenAIImageTestSSEEvent(events []openAIImageTestSSEEvent, name string) (openAIImageTestSSEEvent, bool) {
	for _, event := range events {
		if event.Name == name {
			return event, true
		}
	}
	return openAIImageTestSSEEvent{}, false
}

func parseOpenAIImageTestSSEEvents(body string) []openAIImageTestSSEEvent {
	chunks := strings.Split(body, "\n\n")
	events := make([]openAIImageTestSSEEvent, 0, len(chunks))
	for _, chunk := range chunks {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		var event openAIImageTestSSEEvent
		for _, line := range strings.Split(chunk, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				event.Name = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
			case strings.HasPrefix(line, "data: "):
				event.Data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			}
		}
		if event.Name != "" || event.Data != "" {
			events = append(events, event)
		}
	}
	return events
}
