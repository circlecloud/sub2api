// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_passthrough_processor.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/json"
	"strings"
)

// GeminiPassthroughProcessor forwards upstream Gemini frames unchanged while
// reusing responseState for accounting, terminal detection, the input-side
// policy-block shape and tool-generation failure latching.
//
// The output is cut from the RAW frame (json.RawMessage), never re-marshalled
// from the decoded structs: GeminiResponse/GeminiPart are allow-lists and would
// silently drop safetyRatings, citationMetadata, avgLogprobs and anything new.
type GeminiPassthroughProcessor struct {
	responseState
	started bool
}

// NewGeminiPassthroughProcessor creates the native Gemini output processor.
func NewGeminiPassthroughProcessor() *GeminiPassthroughProcessor {
	return &GeminiPassthroughProcessor{}
}

// MessageStartSent reports whether any response frame was forwarded.
func (p *GeminiPassthroughProcessor) MessageStartSent() bool { return p.started }

// ProcessLine handles one SSE `data:` line.
func (p *GeminiPassthroughProcessor) ProcessLine(line string) []byte {
	response := p.decodeLine(line)
	if response == nil {
		return nil
	}
	terminalBefore := p.terminal
	forward := p.observe(response)
	if p.err != nil {
		return nil
	}

	if !forward && !(response.Kind == GeminiJSONUsageOnly && terminalBefore) {
		return nil
	}
	raw := unwrapGeminiResponseFrame(line)
	if raw == nil {
		return nil
	}
	p.started = true
	var out bytes.Buffer
	out.Grow(len(raw) + 8)
	out.WriteString("data: ")
	out.Write(raw)
	out.WriteString("\n\n")
	return out.Bytes()
}

// Finish validates the terminal and returns final usage. Nothing is emitted:
// Gemini streams end at the last response frame.
func (p *GeminiPassthroughProcessor) Finish() ([]byte, *ClaudeUsage) {
	usage := p.UsageSnapshot()
	_ = p.ValidateTerminal()
	return nil, usage
}

// unwrapGeminiResponseFrame returns the `response` object of a v1internal frame
// (or the frame itself when the upstream sent bare Gemini JSON), compacted.
func unwrapGeminiResponseFrame(line string) []byte {
	data := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "data:"))
	var outer map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &outer); err != nil {
		return nil
	}
	raw := json.RawMessage(data)
	if inner, ok := outer["response"]; ok && !isNullJSON(inner) {
		raw = inner
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil
	}
	return compact.Bytes()
}
