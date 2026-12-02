package antigravityide

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestConnectionTestSSEReaderPreservesEmptyErrorEvents(t *testing.T) {
	for _, tc := range []struct {
		name, wire, event, id string
	}{
		{"terminated", "event: error\n\n", "error", ""},
		{"final-without-newline", "event: error", "error", ""},
		{"final-with-newline", "event: error\n", "error", ""},
		{"crlf", "event: error\r\nid: 42\r\n\r\n", "error", "42"},
		{"case-and-whitespace", "event:  ERROR \n\n", " ERROR ", ""},
		{"other-events-filtered", ": heartbeat\n\nevent: status\n\nid: ignored\n\nevent: error\n\n", "error", ""},
		{"explicit-empty-data", "event: error\ndata:\n\n", "error", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := NewConnectionTestSSEReader(strings.NewReader(tc.wire), 0)
			frame, err := reader.ReadFrame()
			if err != nil || frame == nil {
				t.Fatalf("empty error event lost: frame=%+v err=%v", frame, err)
			}
			if frame.Event != tc.event || frame.ID != tc.id || frame.Data != "" || frame.Done {
				t.Fatalf("error frame changed: %+v", frame)
			}
			if frame, err := reader.ReadFrame(); frame != nil || !errors.Is(err, io.EOF) {
				t.Fatalf("unexpected following event: frame=%+v err=%v", frame, err)
			}
		})
	}
}

func TestConnectionTestSSEReaderKeepsOrdinaryFilteringIsolated(t *testing.T) {
	wire := "event: status\n\nevent: error\n\ndata: [DONE]\n\n"
	ordinary := NewSSEReader(strings.NewReader(wire), 0)
	frame, err := ordinary.ReadFrame()
	if err != nil || frame == nil || !frame.Done || frame.Event != "" {
		t.Fatalf("ordinary non-data filtering changed: frame=%+v err=%v", frame, err)
	}
	probe := NewConnectionTestSSEReader(strings.NewReader(wire), 0)
	frame, err = probe.ReadFrame()
	if err != nil || frame == nil || frame.Event != "error" || frame.Done {
		t.Fatalf("probe did not expose error before done: frame=%+v err=%v", frame, err)
	}
	frame, err = probe.ReadFrame()
	if err != nil || frame == nil || !frame.Done || frame.Event != "" {
		t.Fatalf("following done frame changed: frame=%+v err=%v", frame, err)
	}
}

func TestConnectionTestSSEReaderKeepsDataAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name, wire, data string
		done             bool
	}{
		{"error-with-done-data", "event: error\ndata: [DONE]\n\n", "[DONE]", true},
		{"error-with-json", "event: error\ndata: {\ndata: \"error\":{}}\n\n", "{\n\"error\":{}}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame, err := NewConnectionTestSSEReader(strings.NewReader(tc.wire), 0).ReadFrame()
			if err != nil || frame == nil || frame.Event != "error" || frame.Data != tc.data || frame.Done != tc.done {
				t.Fatalf("data frame changed: frame=%+v err=%v", frame, err)
			}
		})
	}
	t.Run("frame-limit", func(t *testing.T) {
		reader := NewConnectionTestSSEReader(strings.NewReader("event: error\n: "+strings.Repeat("x", 64)+"\n\n"), 16)
		if _, err := reader.ReadFrame(); !errors.Is(err, ErrSSEFrameTooLarge) {
			t.Fatalf("frame limit bypassed: %v", err)
		}
	})
	t.Run("read-budget", func(t *testing.T) {
		reader := NewConnectionTestSSEReader(strings.NewReader("event: error\n\n"), 0)
		reader.LimitRemainingBytes(4)
		if _, err := reader.ReadFrame(); !errors.Is(err, ErrSSEReadBudgetExceeded) {
			t.Fatalf("read budget bypassed: %v", err)
		}
	})
}
