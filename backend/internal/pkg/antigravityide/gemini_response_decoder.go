// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_response_decoder.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

// Parse once with UseNumber: function arguments can contain integers above 2^53.
// Never include encoding/json errors in a public error (a field/type error can
// contain user-controlled strings or fragments of a token/prompt).
func decodeResponseJSONObject(body []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var obj map[string]any
	if err := decoder.Decode(&obj); err != nil || obj == nil {
		return nil, ErrInvalidUpstreamResponse
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, ErrInvalidUpstreamResponse
	}
	return obj, nil
}

func normalizeResponseObject(obj map[string]any) (*V1InternalResponse, error) {
	_, responseShape := obj["response"]
	_, candidatesShape := obj["candidates"]
	_, usageShape := obj["usageMetadata"]
	_, feedbackShape := obj["promptFeedback"]
	_, errorShape := obj["error"]
	_, codeShape := obj["code"]
	_, statusShape := obj["status"]
	bareErrorShape := codeShape && statusShape
	if !responseShape && !candidatesShape && !usageShape && !feedbackShape && !errorShape && !bareErrorShape {
		return nil, ErrInvalidUpstreamResponse
	}
	var err error
	outer := responseObject{obj, &err}
	if value, ok := obj["error"]; ok {
		detail, ok := value.(map[string]any)
		if !ok {
			return nil, ErrInvalidUpstreamResponse
		}
		upstream, parseErr := parseGoogleRPCError(detail, 0)
		if parseErr != nil {
			return nil, parseErr
		}
		return nil, upstream
	}
	if bareErrorShape {
		upstream, parseErr := parseGoogleRPCError(obj, 0)
		if parseErr != nil {
			return nil, parseErr
		}
		return nil, upstream
	}
	response := &V1InternalResponse{
		ResponseID: outer.text("responseId"), ModelVersion: outer.text("modelVersion"),
		Kind: GeminiJSONDirectResponse,
	}
	inner := outer
	if _, wrapped := obj["response"]; wrapped {
		inner = outer.object("response")
		response.Kind = GeminiJSONV1InternalResponse
		if value, ok := inner.values["error"]; ok {
			detail, ok := value.(map[string]any)
			if !ok {
				return nil, ErrInvalidUpstreamResponse
			}
			upstream, parseErr := parseGoogleRPCError(detail, 0)
			if parseErr != nil {
				return nil, parseErr
			}
			return nil, upstream
		}
	}
	if _, request := obj["request"]; request {
		return nil, ErrInvalidUpstreamResponse
	}
	r := &response.Response
	r.extraFields = responseExtraFields(inner, "candidates", "usageMetadata", "responseId", "modelVersion", "promptFeedback")
	r.ResponseID, r.ModelVersion = inner.text("responseId"), inner.text("modelVersion")
	usageContainer := inner
	if !inner.has("usageMetadata") && outer.has("response") && outer.has("usageMetadata") {
		usageContainer = outer
	}
	if usageContainer.has("usageMetadata") {
		usageMap, ok := usageContainer.values["usageMetadata"].(map[string]any)
		if !ok {
			if err == nil {
				err = ErrInvalidUpstreamResponse
			}
		} else {
			var usageErr error
			usage := decodeResponseUsage(responseObject{values: usageMap, err: &usageErr})
			if usageErr != nil {
				if err == nil {
					err = usageErr
				}
			} else {
				r.UsageMetadata = usage
			}
		}
		if !inner.has("candidates") && !inner.has("promptFeedback") {
			response.Kind = GeminiJSONUsageOnly
		}
	}
	for _, candidate := range inner.array("candidates") {
		c := inner.child(candidate)
		out := GeminiCandidate{FinishReason: c.text("finishReason"), Index: c.integer("index"), extraFields: responseExtraFields(c, "content", "finishReason", "index", "groundingMetadata")}
		if c.has("content") {
			content := c.object("content")
			out.Content = &GeminiContent{Role: content.text("role"), extraFields: responseExtraFields(content, "role", "parts")}
			for _, value := range content.array("parts") {
				part := decodeResponsePart(content.child(value))
				out.Content.Parts = append(out.Content.Parts, part)
			}
		}
		if c.has("groundingMetadata") {
			out.GroundingMetadata = decodeGrounding(c.object("groundingMetadata"))
		}
		r.Candidates = append(r.Candidates, out)
	}
	if inner.has("promptFeedback") {
		feedback := inner.object("promptFeedback")
		r.PromptFeedback = &GeminiPromptFeedback{BlockReason: feedback.text("blockReason"), extraFields: responseExtraFields(feedback, "blockReason")}
	}
	response.ResponseID = firstNonEmpty(response.ResponseID, r.ResponseID)
	response.ModelVersion = firstNonEmpty(response.ModelVersion, r.ModelVersion)
	if err != nil {
		return response, err
	}
	return response, nil
}

// responseObject shares a single validation error through nested objects. Only
// known fields are inspected; new auxiliary fields are forward compatible.
// A present null is not the same thing as an omitted scalar/object/array.
type responseObject struct {
	values map[string]any
	err    *error
}

func (o responseObject) fail() {
	if *o.err == nil {
		*o.err = ErrInvalidUpstreamResponse
	}
}
func (o responseObject) has(key string) bool { _, ok := o.values[key]; return ok }
func (o responseObject) child(value any) responseObject {
	obj, ok := value.(map[string]any)
	if !ok {
		o.fail()
	}
	return responseObject{obj, o.err}
}
func (o responseObject) object(key string) responseObject { return o.child(o.values[key]) }
func (o responseObject) text(key string) string {
	value, err := responseString(o.values, key)
	if err != nil {
		o.fail()
	}
	return value
}
func (o responseObject) integer(key string) int {
	value, err := responseInt(o.values, key)
	if err != nil {
		o.fail()
	}
	return value
}
func (o responseObject) boolean(key string) bool {
	value, exists := o.values[key]
	if !exists {
		return false
	}
	b, ok := value.(bool)
	if !ok {
		o.fail()
	}
	return b
}
func (o responseObject) array(key string) []any {
	value, err := responseArray(o.values, key)
	if err != nil {
		o.fail()
	}
	return value
}
func responseString(obj map[string]any, key string) (string, error) {
	value, exists := obj[key]
	if !exists {
		return "", nil
	}
	s, ok := value.(string)
	if !ok {
		return "", ErrInvalidUpstreamResponse
	}
	return s, nil
}
func responseInt(obj map[string]any, key string) (int, error) {
	value, exists := obj[key]
	if !exists {
		return 0, nil
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, ErrInvalidUpstreamResponse
	}
	n, err := strconv.ParseInt(string(number), 10, strconv.IntSize)
	if err != nil || n < 0 {
		return 0, ErrInvalidUpstreamResponse
	}
	return int(n), nil
}
func responseArray(obj map[string]any, key string) ([]any, error) {
	value, exists := obj[key]
	if !exists {
		return nil, nil
	}
	array, ok := value.([]any)
	if !ok {
		return nil, ErrInvalidUpstreamResponse
	}
	return array, nil
}

func decodeResponsePart(o responseObject) GeminiPart {
	payloads := 0
	for _, key := range []string{"text", "inlineData", "functionCall", "functionResponse"} {
		if o.has(key) {
			payloads++
		}
	}
	if payloads > 1 {
		o.fail()
	}
	part := GeminiPart{Text: o.text("text"), Thought: o.boolean("thought"), ThoughtSignature: o.text("thoughtSignature"), extraFields: responseExtraFields(o, "text", "thought", "thoughtSignature", "inlineData", "functionCall", "functionResponse")}
	if o.has("inlineData") {
		data := o.object("inlineData")
		part.InlineData = &GeminiInlineData{MimeType: data.text("mimeType"), Data: data.text("data"), extraFields: responseExtraFields(data, "mimeType", "data")}
		if part.InlineData.MimeType == "" || part.InlineData.Data == "" || !validResponseBase64(part.InlineData.Data) {
			o.fail()
		}
	}
	if o.has("functionCall") {
		call := o.object("functionCall")
		part.FunctionCall = &GeminiFunctionCall{Name: call.text("name"), ID: call.text("id"), Args: map[string]any{}, extraFields: responseExtraFields(call, "name", "id", "args")}
		if part.FunctionCall.Name == "" || !call.has("args") {
			o.fail()
		}
		if call.has("args") {
			part.FunctionCall.Args = call.object("args").values
		}

		if nested := call.text("thoughtSignature"); part.ThoughtSignature == "" {
			part.ThoughtSignature = nested
			part.signatureInCall = nested != ""
		}
	}
	if o.has("functionResponse") {
		fr := o.object("functionResponse")
		payload := fr.object("response")
		part.FunctionResponse = &GeminiFunctionResponse{Name: fr.text("name"), ID: fr.text("id"), Response: payload.values, extraFields: responseExtraFields(fr, "name", "id", "response", "parts")}
		if part.FunctionResponse.Name == "" || !fr.has("response") {
			o.fail()
		}
		appendParts := func(container responseObject) {
			for _, value := range container.array("parts") {
				part.FunctionResponse.Parts = append(part.FunctionResponse.Parts, decodeResponsePart(container.child(value)))
			}
		}

		if fr.has("parts") {
			appendParts(fr)
		}
		if payload.has("parts") {
			appendParts(payload)
			delete(payload.values, "parts")
		}
	}

	if o.has("fileData") || o.has("videoMetadata") || o.has("executableCode") || o.has("codeExecutionResult") {
		if *o.err == nil {
			*o.err = ErrUnsupportedResponsePart
		}
	}
	known := o.has("text") || o.has("thought") || o.has("thoughtSignature") || o.has("inlineData") || o.has("functionCall") || o.has("functionResponse")
	if !known && *o.err == nil {
		*o.err = ErrUnsupportedResponsePart
	}
	return part
}

func validResponseBase64(value string) bool {

	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(value)))
	return err == nil
}

func decodeGrounding(o responseObject) *GeminiGroundingMetadata {
	g := &GeminiGroundingMetadata{extraFields: responseExtraFields(o)}
	for _, value := range o.array("webSearchQueries") {
		s, ok := value.(string)
		if !ok {
			o.fail()
		}
		g.WebSearchQueries = append(g.WebSearchQueries, s)
	}
	for _, value := range o.array("groundingChunks") {
		chunk := o.child(value)
		out := GeminiGroundingChunk{}
		if chunk.has("web") {
			web := chunk.object("web")
			out.Web = &GeminiGroundingWeb{Title: web.text("title"), URI: web.text("uri")}
		}
		g.GroundingChunks = append(g.GroundingChunks, out)
	}
	for _, value := range o.array("groundingSupports") {
		support := o.child(value)
		out := GeminiGroundingSupport{}
		if support.has("segment") {
			segment := support.object("segment")
			out.Segment = &GeminiGroundingSegment{PartIndex: segment.integer("partIndex"), StartIndex: segment.integer("startIndex"), EndIndex: segment.integer("endIndex"), Text: segment.text("text")}
		}
		for _, index := range support.array("groundingChunkIndices") {
			n, err := responseInt(map[string]any{"index": index}, "index")
			if err != nil {
				o.fail()
			}
			out.GroundingChunkIndices = append(out.GroundingChunkIndices, n)
		}
		for _, score := range support.array("confidenceScores") {
			number, ok := score.(json.Number)
			if !ok {
				o.fail()
				continue
			}
			n, err := number.Float64()
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				o.fail()
			}
			out.ConfidenceScores = append(out.ConfidenceScores, n)
		}
		g.GroundingSupports = append(g.GroundingSupports, out)
	}
	key := "searchEntryPoint"
	if !o.has(key) && o.has("entryPoint") {
		key = "entryPoint"
	}
	if o.has(key) {
		entry := o.object(key)
		g.SearchEntryPoint = &GeminiSearchEntryPoint{RenderedContent: entry.text("renderedContent"), SDKBlob: entry.text("sdkBlob")}
	}
	return g
}

type usageFields uint16

const (
	usagePrompt usageFields = 1 << iota
	usageCandidates
	usageCached
	usageTotal
	usageThoughts
	usageCandidateDetails
	usagePromptDetails
)

func decodeResponseUsage(o responseObject) *GeminiUsageMetadata {
	m := &GeminiUsageMetadata{decoded: true, extraFields: responseExtraFields(o, "promptTokenCount", "candidatesTokenCount", "cachedContentTokenCount", "totalTokenCount", "thoughtsTokenCount", "candidatesTokensDetails", "promptTokensDetails")}
	for _, field := range []struct {
		name   string
		mask   usageFields
		target *int
	}{
		{"promptTokenCount", usagePrompt, &m.PromptTokenCount},
		{"candidatesTokenCount", usageCandidates, &m.CandidatesTokenCount},
		{"cachedContentTokenCount", usageCached, &m.CachedContentTokenCount},
		{"totalTokenCount", usageTotal, &m.TotalTokenCount},
		{"thoughtsTokenCount", usageThoughts, &m.ThoughtsTokenCount},
	} {
		if o.has(field.name) {
			m.present |= field.mask
			*field.target = o.integer(field.name)
		}
	}
	for _, field := range []struct {
		name   string
		mask   usageFields
		target *[]GeminiTokenDetail
	}{
		{"candidatesTokensDetails", usageCandidateDetails, &m.CandidatesTokensDetails},
		{"promptTokensDetails", usagePromptDetails, &m.PromptTokensDetails},
	} {
		if o.has(field.name) {
			m.present |= field.mask
		}
		for _, value := range o.array(field.name) {
			d := o.child(value)
			*field.target = append(*field.target, GeminiTokenDetail{Modality: d.text("modality"), TokenCount: d.integer("tokenCount"), extraFields: responseExtraFields(d, "modality", "tokenCount")})
		}
	}
	return m
}

func (m *GeminiUsageMetadata) has(mask usageFields) bool { return !m.decoded || m.present&mask != 0 }

// MarshalJSON preserves explicit zero fields through a normalized-envelope
// round trip. Programmatic values retain their historical omitempty behavior.
func (m GeminiUsageMetadata) MarshalJSON() ([]byte, error) {
	obj := map[string]any{}
	for key, value := range m.extraFields {
		obj[key] = value
	}
	for _, f := range []struct {
		name  string
		mask  usageFields
		value int
	}{
		{"promptTokenCount", usagePrompt, m.PromptTokenCount},
		{"candidatesTokenCount", usageCandidates, m.CandidatesTokenCount},
		{"cachedContentTokenCount", usageCached, m.CachedContentTokenCount},
		{"totalTokenCount", usageTotal, m.TotalTokenCount},
		{"thoughtsTokenCount", usageThoughts, m.ThoughtsTokenCount},
	} {
		if f.value != 0 || (m.decoded && m.present&f.mask != 0) {
			obj[f.name] = f.value
		}
	}
	for _, f := range []struct {
		name  string
		mask  usageFields
		value []GeminiTokenDetail
	}{
		{"candidatesTokensDetails", usageCandidateDetails, m.CandidatesTokensDetails},
		{"promptTokensDetails", usagePromptDetails, m.PromptTokensDetails},
	} {
		if len(f.value) > 0 || (m.decoded && m.present&f.mask != 0) {
			if f.value == nil {
				f.value = []GeminiTokenDetail{}
			}
			obj[f.name] = f.value
		}
	}
	return json.Marshal(obj)
}

func (m *GeminiUsageMetadata) UnmarshalJSON(body []byte) error {
	obj, err := decodeResponseJSONObject(body)
	if err != nil {
		return err
	}
	decoded := decodeResponseUsage(responseObject{obj, &err})
	if err != nil {
		return err
	}
	*m = *decoded
	return nil
}

// ResponseStreamProcessor is the proxy-facing contract shared by Anthropic,
// Chat Completions and Responses output modes. ProcessLine expects one complete
// SSE data frame; ProcessResponse is for normalized non-stream generateContent.
type ResponseStreamProcessor interface {
	ProcessLine(string) []byte
	ProcessResponse(*V1InternalResponse) []byte
	Finish() ([]byte, *ClaudeUsage)
	MessageStartSent() bool
	UpstreamFinishReason() string
	TerminalSeen() bool
	ValidateTerminal() error
	Err() error
	UsageSnapshot() *ClaudeUsage
}

var _ ResponseStreamProcessor = (*StreamingProcessor)(nil)

// responseState is the shared decoder/terminal/accounting state for every wire
// format. A usage snapshot is not content, and transport EOF is not completion.
type responseState struct {
	err               error
	terminal          bool
	contentSeen       bool
	finishReason      string
	usage             GeminiUsageMetadata
	inputTokens       int
	outputTokens      int
	cacheReadTokens   int
	imageOutputTokens int
	searchQueries     map[string]struct{}

	// policyBlocked records an explicit upstream promptFeedback.blockReason.
	policyBlocked bool
	// modelVersion is the last non-empty modelVersion the upstream reported
	// (reported to the gateway as UsageReport.upstream_response_model).
	modelVersion string
}

// UpstreamModelVersion is the last non-empty modelVersion the upstream
// reported; empty means the upstream never declared one.
func (s *responseState) UpstreamModelVersion() string { return s.modelVersion }

func (s *responseState) Err() error         { return s.err }
func (s *responseState) TerminalSeen() bool { return s.terminal }

// UpstreamFinishReason is the explicit upstream finish/block reason.
func (s *responseState) UpstreamFinishReason() string { return s.finishReason }

// UsageSnapshot is a copy of the latest observed accounting, even after a decode
// or upstream failure. Anthropic input is NET; cache read is reported separately.
func (s *responseState) UsageSnapshot() *ClaudeUsage {
	return &ClaudeUsage{InputTokens: s.inputTokens, OutputTokens: s.outputTokens, CacheReadInputTokens: s.cacheReadTokens, ImageOutputTokens: s.imageOutputTokens, ThinkingTokens: nonNegative(s.usage.ThoughtsTokenCount), SearchCount: len(s.searchQueries)}
}

// ValidateTerminal requires an explicit finish/block reason or [DONE] at EOF.
// A content fragment alone does not establish completion.
func (s *responseState) ValidateTerminal() error {
	if s.err == nil {
		if !s.terminal {
			s.err = ErrMissingTerminal
		} else if !s.contentSeen && s.finishReason == "" {
			s.err = ErrEmptyUpstreamResponse
		}
	}
	return s.err
}

// PolicyBlocked reports an explicit upstream input-side policy refusal.
func (s *responseState) PolicyBlocked() bool { return s.policyBlocked }

func (s *responseState) decodeLine(line string) *V1InternalResponse {
	generationLatched := s.toolCallGenerationError() != nil
	if s.err != nil && !generationLatched {
		return nil
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "data:") {
		return nil
	}
	data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if data == "" {
		return nil
	}
	if data == "[DONE]" {
		if !generationLatched {
			s.terminal = true
		}
		return nil
	}
	response, err := DecodeV1InternalResponse([]byte(data))
	if err != nil {

		if generationLatched {
			return nil
		}
		if response != nil {

			if reason, ok := responseToolCallGenerationReason(response); ok {
				s.finishReason = reason
				s.terminal = true
				s.err = &ToolCallGenerationError{Reason: reason}
				s.observeUsageWhileGenerationErrorLatched(response.Response.UsageMetadata)
				return nil
			}
			s.observeUsage(response.Response.UsageMetadata)
		}
		if s.err == nil {
			s.err = err
		}
		return nil
	}
	if generationLatched && response.Kind != GeminiJSONUsageOnly {
		return nil
	}
	if mv := firstNonEmpty(response.Response.ModelVersion, response.ModelVersion); mv != "" {
		s.modelVersion = mv
	}
	return response
}

// observe accounts even usage-only frames after finishReason. Content ends at
// the first terminal candidate; final completion is delayed until Finish so a
// trailing usage correction (including a DOWNWARD correction to zero) wins.
func (s *responseState) observe(response *V1InternalResponse) bool {
	if response == nil {
		return false
	}
	if s.toolCallGenerationError() != nil {
		if response.Kind == GeminiJSONUsageOnly {
			s.observeUsageWhileGenerationErrorLatched(response.Response.UsageMetadata)
		}
		return false
	}
	if s.err != nil {
		return false
	}
	r := &response.Response

	s.observeUsage(r.UsageMetadata)
	if s.err != nil {
		return false
	}
	wasTerminal := s.terminal
	if len(r.Candidates) > 0 {
		candidate := &r.Candidates[0]
		if candidate.GroundingMetadata != nil && !wasTerminal {
			if s.searchQueries == nil {
				s.searchQueries = make(map[string]struct{})
			}
			for _, query := range candidate.GroundingMetadata.WebSearchQueries {
				if strings.TrimSpace(query) != "" {
					s.searchQueries[query] = struct{}{}
				}
			}
		}
		if !s.terminal {
			s.observeReason(candidate.FinishReason)
			if s.toolCallGenerationError() != nil {
				return false
			}
		}
		if candidate.Content != nil {
			for _, part := range candidate.Content.Parts {
				if part.InlineData != nil && mimeToImageFormat(part.InlineData.MimeType) == "" {
					s.err = ErrUnsupportedResponsePart
					return false
				}
				if part.FunctionResponse != nil {

					s.err = ErrUnsupportedResponsePart
					return false
				}
			}
		}
	}
	if !s.terminal && r.PromptFeedback != nil && r.PromptFeedback.BlockReason != "" && r.PromptFeedback.BlockReason != "BLOCK_REASON_UNSPECIFIED" {
		s.policyBlocked = true
		s.observeReason(r.PromptFeedback.BlockReason)
		if s.toolCallGenerationError() != nil {
			return false
		}
	}
	if s.err != nil || wasTerminal {
		return false
	}
	hasContent := responseHasContent(r)
	s.contentSeen = s.contentSeen || hasContent
	return hasContent || s.terminal
}

func (s *responseState) toolCallGenerationError() *ToolCallGenerationError {
	var generation *ToolCallGenerationError
	if errors.As(s.err, &generation) {
		return generation
	}
	return nil
}

func knownToolCallGenerationReason(reason string) (string, bool) {
	reason = strings.TrimSpace(reason)
	switch reason {
	case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS":
		return reason, true
	default:
		return "", false
	}
}

// responseToolCallGenerationReason inspects already-decoded terminal metadata
// from a partial response. Candidate finishReason has the same precedence as in
// observe; an unrelated free-form value must not make prompt feedback eligible.
func responseToolCallGenerationReason(response *V1InternalResponse) (string, bool) {
	if response == nil {
		return "", false
	}
	r := &response.Response
	if len(r.Candidates) > 0 {
		reason := strings.TrimSpace(r.Candidates[0].FinishReason)
		if known, ok := knownToolCallGenerationReason(reason); ok {
			return known, true
		}
		if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			return "", false
		}
	}
	if r.PromptFeedback != nil {
		return knownToolCallGenerationReason(r.PromptFeedback.BlockReason)
	}
	return "", false
}

func (s *responseState) observeReason(reason string) {
	if known, ok := knownToolCallGenerationReason(reason); ok {
		s.finishReason = known
		s.terminal = true
		s.err = &ToolCallGenerationError{Reason: known}
		return
	}
	reason = strings.TrimSpace(reason)
	switch reason {
	case "", "FINISH_REASON_UNSPECIFIED":
		return
	default:

		s.finishReason = reason
		s.terminal = true
	}
}

func responseHasContent(r *GeminiResponse) bool {
	if len(r.Candidates) == 0 {
		return false
	}
	candidate := &r.Candidates[0]
	if candidate.Content != nil {
		for _, part := range candidate.Content.Parts {
			if part.Text != "" || part.ThoughtSignature != "" || part.InlineData != nil || part.FunctionCall != nil {
				return true
			}
		}
	}
	return candidate.GroundingMetadata != nil && buildGroundingText(candidate.GroundingMetadata) != ""
}

// observeUsageWhileGenerationErrorLatched accepts only an already-decoded
// usage-only tail frame. Accounting may advance, but neither a bad snapshot nor
// any later frame can replace the original generation error or finish reason.
func (s *responseState) observeUsageWhileGenerationErrorLatched(m *GeminiUsageMetadata) {
	if m == nil || s.toolCallGenerationError() == nil {
		return
	}
	next := *s
	next.err = nil
	next.observeUsage(m)
	if next.err != nil {
		return
	}
	s.usage = next.usage
	s.inputTokens = next.inputTokens
	s.outputTokens = next.outputTokens
	s.cacheReadTokens = next.cacheReadTokens
	s.imageOutputTokens = next.imageOutputTokens
}

func (s *responseState) observeUsage(m *GeminiUsageMetadata) {
	if m == nil {
		return
	}
	if m.decoded {
		s.usage.decoded = true
		s.usage.present |= m.present
	}
	s.usage.extraFields = mergeResponseExtraFields(s.usage.extraFields, m.extraFields)

	if m.has(usagePrompt) {
		s.usage.PromptTokenCount = m.PromptTokenCount
	}
	if m.has(usageCandidates) {
		s.usage.CandidatesTokenCount = m.CandidatesTokenCount
	}
	if m.has(usageCached) {
		s.usage.CachedContentTokenCount = m.CachedContentTokenCount
	}
	if m.has(usageTotal) {
		s.usage.TotalTokenCount = m.TotalTokenCount
	}
	if m.has(usageThoughts) {
		s.usage.ThoughtsTokenCount = m.ThoughtsTokenCount
	}
	if m.has(usageCandidateDetails) {
		s.usage.CandidatesTokensDetails = mergeTokenDetailSnapshots(s.usage.CandidatesTokensDetails, m.CandidatesTokensDetails)
	}
	if m.has(usagePromptDetails) {
		s.usage.PromptTokensDetails = mergeTokenDetailSnapshots(s.usage.PromptTokensDetails, m.PromptTokensDetails)
	}
	prompt := nonNegative(s.usage.PromptTokenCount)
	s.cacheReadTokens = min(prompt, nonNegative(s.usage.CachedContentTokenCount))
	s.inputTokens = prompt - s.cacheReadTokens
	candidates, thoughts := nonNegative(s.usage.CandidatesTokenCount), nonNegative(s.usage.ThoughtsTokenCount)
	if candidates > math.MaxInt-thoughts || prompt > math.MaxInt-candidates-thoughts {
		s.err = ErrInvalidUpstreamResponse
		return
	}
	s.outputTokens = candidates + thoughts
	s.imageOutputTokens = nonNegative(s.usage.ImageOutputTokens())
}

func (s *responseState) captureGrounding(target **GeminiGroundingMetadata, value *GeminiGroundingMetadata) {
	if value == nil {
		return
	}
	if *target == nil {
		*target = &GeminiGroundingMetadata{}
	}
	(*target).extraFields = mergeResponseExtraFields((*target).extraFields, value.extraFields)
	if len(value.WebSearchQueries) > 0 {
		(*target).WebSearchQueries = value.WebSearchQueries
	}
	if len(value.GroundingChunks) > 0 {
		(*target).GroundingChunks = value.GroundingChunks
	}
	if len(value.GroundingSupports) > 0 {
		(*target).GroundingSupports = value.GroundingSupports
	}
	if value.SearchEntryPoint != nil {
		(*target).SearchEntryPoint = value.SearchEntryPoint
	}
}
