// Adapted from narrafork-unified-gateway internal/antigravity/agcore/protocol_ir.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// V1InternalPlan controls encoding of the canonical IR to the upstream
// envelope. RequestType/Action can be overridden for future protocol variants,
// while Intent defaults to the request's intent.
type V1InternalPlan struct {
	normalizationErr error
	Project          string
	Model            string
	UserAgent        string
	RequestID        string
	RequestType      string
	Action           string
	Intent           RequestIntent
	SessionID        string
	TrajectoryID     string
	// ConversationID is the agent conversation uuid: the second segment of an
	// agent requestId and the value the official system prompt renders as
	// "Conversation ID". Optional; when empty it is read back from RequestID.
	ConversationID string
	Labels         map[string]string
}

// NewV1InternalPlan creates an upstream plan with protocol-safe defaults.
func NewV1InternalPlan(req *CanonicalRequest, project string) V1InternalPlan {
	plan := V1InternalPlan{Project: project, UserAgent: "antigravity", Intent: IntentAgent}
	if req != nil {
		plan.Model = req.Model
		plan.Intent = req.RequestIntent()
	}

	switch plan.Intent {
	case IntentWebSearch:
		plan.Model = webSearchFallbackModel
	case IntentImageGen:
		plan.RequestID = buildImageGenRequestID()
	case IntentCheckpoint:
		plan.RequestID = buildAgentRequestID("checkpoint", "")

		plan.SessionID = defaultPlanSessionID(project)
	default:

		plan.TrajectoryID = newUUIDString()
		plan.ConversationID = newUUIDString()
		plan.RequestID = buildAgentRequestIDFor(plan.ConversationID, plan.TrajectoryID)
		plan.SessionID = defaultPlanSessionID(project)
		plan.Labels = LabelsForTrajectory(plan.Model, TrajectoryLabels{Cascade: plan.ConversationID, Trajectory: plan.TrajectoryID})
	}
	return plan
}

// defaultPlanSessionID derives a stable sessionId from the project when no
// per-user conversation store is available. It uses the same hash-to-int64
// formatting as requestSessions.prepare, so the value has the captured shape (a
// signed decimal integer string such as "-37507…"). Deriving it from the
// project rather than minting a random number keeps it stable across a
// credential's probes, as the official client's value is across its requests.
func defaultPlanSessionID(project string) string {
	hash := sha256.Sum256([]byte("nug/antigravity/session\x00project\x00" + project))
	return strconv.FormatInt(int64(binary.BigEndian.Uint64(hash[:8])), 10)
}

// V1InternalAction returns the HTTP operation for a request intent. Agent and
// checkpoint use streamGenerateContent SSE; image_gen and web_search use the
// non-streaming generateContent JSON operation.
func V1InternalAction(intent RequestIntent) string {
	switch intent {
	case IntentImageGen, IntentWebSearch:
		return "generateContent"
	default:
		return "streamGenerateContent"
	}
}

// EffectiveAction returns the HTTP operation a transport should pass to
// APIClient.StreamGenerateContent. An explicit plan override is honored for
// migrations, while the intent-derived default follows the captured protocol.
func (p V1InternalPlan) EffectiveAction() string {
	if strings.TrimSpace(p.Action) != "" {
		return strings.TrimSpace(p.Action)
	}
	intent := p.Intent
	if intent == "" {
		switch strings.TrimSpace(p.RequestType) {
		case string(IntentImageGen):
			intent = IntentImageGen
		case string(IntentWebSearch):
			intent = IntentWebSearch
		case string(IntentCheckpoint):
			intent = IntentCheckpoint
		default:
			intent = IntentAgent
		}
	}
	return V1InternalAction(intent)
}

// IsStream reports whether the effective operation returns SSE rather than a
// single JSON body. It is intentionally derived from Action, so a transport
// override cannot accidentally use the wrong response parser.
func (p V1InternalPlan) IsStream() bool {
	return p.EffectiveAction() == "streamGenerateContent"
}

func planV1InternalRequest(req any, plan V1InternalPlan, descriptor *ModelDescriptor, opts TransformOptions) (*V1InternalRequest, error) {
	return planV1InternalRequestWithConnectionTestPolicy(req, plan, descriptor, opts, nil)
}

func planV1InternalRequestWithConnectionTestPolicy(req any, plan V1InternalPlan, descriptor *ModelDescriptor, opts TransformOptions, policy *ConnectionTestPolicy) (*V1InternalRequest, error) {
	if err := validatePlanIdentity(plan); err != nil {
		return nil, err
	}
	canonical, err := canonicalValue(req)
	if err != nil {
		return nil, err
	}
	intent := plan.Intent
	if intent == "" {
		intent = canonical.RequestIntent()
	}
	if intent != IntentAgent && intent != IntentCheckpoint && intent != IntentImageGen && intent != IntentWebSearch {
		return nil, fmt.Errorf("unsupported request intent %q", intent)
	}
	model := physicalModelForEncoding(canonical.Model, plan.Model)
	if model == "" {
		return nil, errors.New("model is required for v1internal encoding")
	}
	canonical, intent, err = normalizeCanonicalRequestForPhysicalModel(canonical, model, intent)
	if err != nil {
		return nil, err
	}
	requestType := strings.TrimSpace(plan.RequestType)
	if requestType == "" {
		requestType = string(intent)
	}
	if plan.UserAgent == "" {
		plan.UserAgent = "antigravity"
	}
	if requestType != string(intent) {
		return nil, fmt.Errorf("request type %q conflicts with intent %q", requestType, intent)
	}
	if plan.Action != "" && plan.Action != V1InternalAction(intent) {
		return nil, fmt.Errorf("action %q conflicts with intent %q", plan.Action, intent)
	}
	if intent == IntentWebSearch {
		model = webSearchFallbackModel
		descriptor = nil
	}
	requestID := strings.TrimSpace(plan.RequestID)
	if intent == IntentWebSearch {
		requestID = ""
	}
	inner, err := canonicalToGemini(canonical, model, intent, plan, descriptor, policy)
	if err != nil {
		return nil, err
	}

	if policy == nil {
		mergeSystemInstructionParts(&inner)
	}

	if intent == IntentAgent {
		inner.Labels = agentRequestLabels(plan, model, descriptor)
	}
	envelope := v1InternalEnvelopeFor(plan, requestType, model, requestID)
	envelope.Request = inner
	return &envelope, nil
}

// agentRequestLabels builds the labels of an agent request for the final
// physical model. Shared by the canonical and the native Gemini encoders so the
// two wires cannot disagree about the trace/model keys.
func agentRequestLabels(plan V1InternalPlan, model string, descriptor *ModelDescriptor) map[string]string {
	labels := cloneStringMap(plan.Labels)
	if labels == nil {
		labels = LabelsForRequest(model, plan.TrajectoryID, 0)
	}
	labels = RelabelForModel(labels, model, "")
	if descriptor != nil {
		if modelEnum := strings.TrimSpace(descriptor.ModelEnum); modelEnum != "" {
			labels["model_enum"] = modelEnum
		} else {
			delete(labels, "model_enum")
		}
	}
	return labels
}

// v1InternalEnvelopeFor is the ONE place the upstream envelope header
// {project, requestId, userAgent, requestType, model} is filled. The canonical
// encoder sets Request on the returned value; the native Gemini encoder copies
// the header into rawV1InternalRequest. Request is left zero.
func v1InternalEnvelopeFor(plan V1InternalPlan, requestType, model, requestID string) V1InternalRequest {
	userAgent := plan.UserAgent
	if userAgent == "" {
		userAgent = "antigravity"
	}
	return V1InternalRequest{
		Project: projectOrEmpty(plan.Project), RequestID: requestID, UserAgent: userAgent,
		RequestType: requestType, Model: model,
	}
}

// geminiToolResultRole is the role a functionResponse rides for model. Tool
// results ride a different role per family: AGCAP-20260920-B captured Gemini
// replaying functionResponse under role=model while the Claude request in the
// same conversation used role=user, so this split is upstream's.
func geminiToolResultRole(model string) string {
	if isGeminiPhysicalModel(model) {
		return "model"
	}
	return "user"
}

// isRealThoughtSignature reports whether sig is an upstream-minted signature.
// The validator-skip token is what WE substitute on unsigned calls and proves
// nothing about which family produced a turn.
func isRealThoughtSignature(sig string) bool {
	return sig != "" && sig != geminiUnsignedToolCallToken
}

// dropUnsignedThought is the unsigned-thinking replay rule (see the long
// comment in canonicalToGemini): an unsigned thought is kept only for
// same-family Gemini history (keepUnsigned) and only when it carries text.
func dropUnsignedThought(thought bool, signature, text string, keepUnsigned bool) bool {
	return thought && signature == "" && (!keepUnsigned || text == "")
}

// replayedCallSignature is the unsigned-tool-call replay rule (see the long
// comment in canonicalToGemini): for a Gemini target only the FIRST
// functionCall of an assistant turn with no really-signed call gets the
// documented validator-skip token. A real signature is never replaced.
func replayedCallSignature(signature string, targetGemini, firstInTurn, turnHasSignedCall bool) string {
	if signature == "" && targetGemini && firstInTurn && !turnHasSignedCall {
		return geminiUnsignedToolCallToken
	}
	return signature
}

// noFunctionToolsShape is the Gemini no-tools signal: an explicit empty
// functionDeclarations list plus mode=NONE. See canonicalToGemini.
func noFunctionToolsShape() ([]GeminiToolDeclaration, *GeminiToolConfig) {
	return []GeminiToolDeclaration{{FunctionDeclarations: []GeminiFunctionDecl{}}},
		&GeminiToolConfig{FunctionCallingConfig: &GeminiFunctionCallingConfig{Mode: "NONE"}}
}

// validFunctionCallingMode is the set of function-calling modes accepted from
// any client wire.
func validFunctionCallingMode(mode string) bool {
	switch mode {
	case "AUTO", "ANY", "NONE", "VALIDATED":
		return true
	}
	return false
}

// mergeSystemInstructionParts collapses systemInstruction into ONE text part,
// joined with the same separator applyOfficialSystemPrompt uses between the
// official prompt and the caller's text, so the two paths produce the same
// shape. Empty parts are skipped exactly as that function skips them. System
// parts are text-only (canonicalToGemini rejects anything else), so no content
// is lost. A single-part or absent instruction is left untouched.
func mergeSystemInstructionParts(inner *GeminiRequest) {
	if inner == nil || inner.SystemInstruction == nil || len(inner.SystemInstruction.Parts) <= 1 {
		return
	}
	var texts []string
	for _, part := range inner.SystemInstruction.Parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	inner.SystemInstruction = &GeminiContent{Role: "user", Parts: []GeminiPart{{Text: strings.Join(texts, clientSystemSeparator)}}}
}

func physicalModelForEncoding(clientModel, plannedModel string) string {
	clientModel = strings.TrimSpace(clientModel)
	model := strings.TrimSpace(plannedModel)
	if model == "" {
		model = clientModel
	}
	if normalizeModelID(model) == normalizeModelID(clientModel) {
		if candidates := CompatiblePhysicalModels(model); len(candidates) > 0 {
			return normalizeModelID(candidates[0])
		}
	}
	return normalizeModelID(model)
}

func canonicalRequestForPhysicalModel(request CanonicalRequest, physicalModel string) CanonicalRequest {
	if isGeminiPhysicalModel(physicalModel) {
		request.Thinking = nil
		request.Reasoning = nil
	}
	return request
}

// EncodeV1InternalRequest serializes a canonical IR using a V1InternalPlan.
// req accepts either CanonicalRequest or *CanonicalRequest to keep migration
// call sites ergonomic while maintaining one encoder implementation.
func EncodeV1InternalRequest(req any, plan V1InternalPlan, descriptors ...*ModelDescriptor) ([]byte, error) {
	return EncodeV1InternalRequestWithConnectionTestPolicy(req, plan, nil, descriptors...)
}

// EncodeV1InternalRequestWithConnectionTestPolicy selects trusted prepared test
// fields before generation planning, retaining ordinary intent and history checks.
func EncodeV1InternalRequestWithConnectionTestPolicy(req any, plan V1InternalPlan, policy *ConnectionTestPolicy, descriptors ...*ModelDescriptor) ([]byte, error) {
	canonical, err := canonicalValue(req)
	if err != nil {
		return nil, err
	}
	model := physicalModelForEncoding(canonical.Model, plan.Model)
	descriptor := matchingModelDescriptor(model, descriptors)
	encoded, err := planV1InternalRequestWithConnectionTestPolicy(&canonical, plan, descriptor, TransformOptions{}, policy)
	if err != nil {
		return nil, err
	}
	if policy != nil {
		return marshalConnectionTestRequest(encoded)
	}
	return json.Marshal(encoded)
}

func canonicalValue(req any) (CanonicalRequest, error) {
	switch value := req.(type) {
	case CanonicalRequest:
		return value, nil
	case *CanonicalRequest:
		if value == nil {
			return CanonicalRequest{}, errors.New("canonical request is nil")
		}
		return *value, nil
	default:
		return CanonicalRequest{}, fmt.Errorf("expected CanonicalRequest or *CanonicalRequest, got %T", req)
	}
}

func canonicalToGemini(c CanonicalRequest, model string, intent RequestIntent, plan V1InternalPlan, descriptor *ModelDescriptor, policy *ConnectionTestPolicy) (GeminiRequest, error) {
	if len(c.Messages) == 0 {
		return GeminiRequest{}, errors.New("canonical request has no contents")
	}
	if err := validateCanonicalParameters(c); err != nil {
		return GeminiRequest{}, err
	}
	if err := validateIntentBoundary(c, model, intent); err != nil {
		return GeminiRequest{}, err
	}
	if err := validateConnectionTestPolicy(policy, model, intent, descriptor); err != nil {
		return GeminiRequest{}, err
	}
	if policy != nil && !isGeminiPhysicalModel(model) {
		if err := validateNonGeminiThinkingControl(c.Thinking); err != nil {
			return GeminiRequest{}, err
		}
	}

	encoder, err := encoderForProtocol(c.Protocol)
	if err != nil {
		return GeminiRequest{}, err
	}

	toolNames := make(map[string]string)
	inner := GeminiRequest{}
	if len(c.System) > 0 {
		for _, part := range c.System {
			if part.Kind != PartText {
				return GeminiRequest{}, fmt.Errorf("system instructions support text only, got %q", part.Kind)
			}
		}
		system := make([]CanonicalPart, len(c.System))
		for i, part := range c.System {
			part.ThoughtSignature = ""
			system[i] = part
		}
		parts, err := canonicalPartsToGeminiWithToolNames(system, nil)
		if err != nil {
			return GeminiRequest{}, fmt.Errorf("system: %w", err)
		}
		inner.SystemInstruction = &GeminiContent{Role: "user", Parts: parts}
	}

	toolRole := geminiToolResultRole(model)
	targetGemini := isGeminiPhysicalModel(model)
	signedTurn := assistantTurnsWithRealSignature(c.Messages)
	callTurn, turnHasSignedCall := assistantTurnToolCallSignatures(c.Messages)

	turnCallSeen := map[int]bool{}
	for i, message := range c.Messages {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		switch role {
		case "assistant", "model":
			role = "model"
		case "user", "tool":
			role = "user"
		case "system", "developer":
			role = "system"
		default:
			return GeminiRequest{}, fmt.Errorf("message %d: unsupported role %q", i, message.Role)
		}

		if role == "system" && encoder.placeSystemMessage(len(inner.Contents) == 0, intent) == systemInPlaceAsUser {
			for _, part := range message.Parts {
				if part.Kind != PartText {
					return GeminiRequest{}, fmt.Errorf("message %d system content supports text only", i)
				}
			}
			role = "user"
		}

		keepUnsignedThoughts := role == "model" && targetGemini && signedTurn[i]
		// Split a mixed user text/tool-result message into contiguous role runs;
		// never label the user's own text as Gemini model output.
		var run []GeminiPart
		runRole := ""
		flush := func() {
			if len(run) == 0 {
				return
			}
			if runRole == "system" {
				if inner.SystemInstruction == nil {
					inner.SystemInstruction = &GeminiContent{Role: "user"}
				}
				inner.SystemInstruction.Parts = append(inner.SystemInstruction.Parts, run...)
			} else {
				inner.Contents = appendGeminiContent(inner.Contents, runRole, run)
			}
			run = nil
		}
		for _, part := range message.Parts {
			if role == "system" && part.Kind != PartText {
				return GeminiRequest{}, fmt.Errorf("message %d system content supports text only", i)
			}
			partRole := role
			if part.Kind == PartToolCall && role != "model" {
				return GeminiRequest{}, fmt.Errorf("message %d: tool call must be in assistant history", i)
			}
			if part.Kind == PartToolResult {
				if message.Role != "user" && message.Role != "tool" {
					return GeminiRequest{}, fmt.Errorf("message %d: tool result must be in user/tool history", i)
				}
				partRole = toolRole
			}

			if dropUnsignedThought(part.Kind == PartThinking || part.Thought, part.ThoughtSignature, part.Text, keepUnsignedThoughts) {

				continue
			}

			if role != "model" && part.Kind == PartText {
				part.ThoughtSignature = ""
			}

			if part.Kind == PartToolCall && targetGemini && role == "model" {
				turn := callTurn[i]
				first := !turnCallSeen[turn]
				turnCallSeen[turn] = true
				part.ThoughtSignature = replayedCallSignature(part.ThoughtSignature, targetGemini, first, turnHasSignedCall[turn])
			}
			parts, err := canonicalPartsToGeminiWithToolNames([]CanonicalPart{part}, toolNames)
			if err != nil {
				return GeminiRequest{}, fmt.Errorf("message %d: %w", i, err)
			}
			if partRole != runRole {
				flush()
				runRole = partRole
			}
			run = append(run, parts...)
		}
		flush()
	}
	if len(inner.Contents) == 0 {
		return GeminiRequest{}, errors.New("request has no replayable content")
	}
	if policy != nil {
		inner.SystemInstruction = policy.SystemInstruction
		inner.ToolConfig = policy.ToolConfig
	}

	switch intent {
	case IntentImageGen:
		if policy != nil {
			inner.GenerationConfig = policy.GenerationConfig
			return inner, nil
		}

		imageConfig := &GeminiImageConfig{ImageSize: defaultImageSize}
		if c.ImageConfig != nil {
			*imageConfig = *c.ImageConfig
			if imageConfig.ImageSize == "" {
				imageConfig.ImageSize = defaultImageSize
			}
		}

		inner.GenerationConfig = &GeminiGenerationConfig{CandidateCount: 1, ImageConfig: imageConfig}
		return inner, nil
	case IntentWebSearch:
		inner.Tools = []GeminiToolDeclaration{{GoogleSearch: &GeminiGoogleSearch{EnhancedContent: &GeminiEnhancedContent{ImageSearch: &GeminiImageSearch{MaxResultCount: 5}}}}}
		inner.GenerationConfig = &GeminiGenerationConfig{CandidateCount: 1}
		return inner, nil
	case IntentCheckpoint:

		inner.SessionID = plan.SessionID
		inner.GenerationConfig = &GeminiGenerationConfig{ThinkingConfig: &GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: ThinkingLevelLow}}
		return inner, nil
	}
	functionTools, err := geminiFunctionTools(c.Tools)
	if err != nil {
		return GeminiRequest{}, err
	}
	if len(functionTools) > 0 {

		inner.Tools = functionTools

		if config := encoder.functionCallingConfig(c.ToolChoice); config != nil {
			inner.ToolConfig = &GeminiToolConfig{FunctionCallingConfig: config}
		}
	} else if isGeminiPhysicalModel(model) && policy == nil {

		inner.Tools, inner.ToolConfig = noFunctionToolsShape()
	}
	inner.SessionID = plan.SessionID
	if policy != nil {
		inner.GenerationConfig = policy.GenerationConfig
		inner.ToolConfig = policy.ToolConfig
		return inner, nil
	}
	generationConfig, err := buildCanonicalAgentGenerationConfig(c, model, descriptor)
	if err != nil {
		return GeminiRequest{}, err
	}
	inner.GenerationConfig = generationConfig
	return inner, nil
}

// assistantTurnsWithRealSignature marks, per message index, whether the
// assistant TURN the message belongs to carries at least one real upstream
// signature. A turn is a maximal run of consecutive assistant/model messages:
// Responses and Chat split one model turn across several messages (a reasoning
// item, the answer message, each function_call), and the signature Gemini mints
// for the turn rides the final text or the call, never the thought part. Judging
// per message would therefore never keep a Responses reasoning item's thoughts.
//
// The validator-skip token is not a real signature: it is what WE substitute on
// unsigned calls and proves nothing about which family produced the turn.
func assistantTurnsWithRealSignature(messages []CanonicalMessage) []bool {
	out := make([]bool, len(messages))
	isAssistant := func(m CanonicalMessage) bool {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		return role == "assistant" || role == "model"
	}
	for start := 0; start < len(messages); {
		if !isAssistant(messages[start]) {
			start++
			continue
		}
		end := start
		signed := false
		for end < len(messages) && isAssistant(messages[end]) {
			for _, part := range messages[end].Parts {
				if isRealThoughtSignature(part.ThoughtSignature) {
					signed = true
				}
			}
			end++
		}
		for k := start; k < end; k++ {
			out[k] = signed
		}
		start = end
	}
	return out
}

// assistantTurnToolCallSignatures groups messages into assistant turns (maximal
// runs of consecutive assistant/model messages, the same grouping as
// assistantTurnsWithRealSignature) and reports, per turn, whether any of its
// functionCall parts carries a real upstream signature. turn[i] is the turn
// index of message i, or -1 for a non-assistant message.
func assistantTurnToolCallSignatures(messages []CanonicalMessage) (turn []int, hasSignedCall []bool) {
	turn = make([]int, len(messages))
	isAssistant := func(m CanonicalMessage) bool {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		return role == "assistant" || role == "model"
	}
	for i := 0; i < len(messages); {
		if !isAssistant(messages[i]) {
			turn[i] = -1
			i++
			continue
		}
		id := len(hasSignedCall)
		signed := false
		for ; i < len(messages) && isAssistant(messages[i]); i++ {
			turn[i] = id
			for _, part := range messages[i].Parts {
				if part.Kind == PartToolCall && isRealThoughtSignature(part.ThoughtSignature) {
					signed = true
				}
			}
		}
		hasSignedCall = append(hasSignedCall, signed)
	}
	return turn, hasSignedCall
}

// appendGeminiContent appends one role run to contents, merging it into the
// previous content when both are parallel tool traffic of the same kind (B10).
//
// Chat Completions sends each tool result as its own message and Responses sends
// each function_call / function_call_output as its own item, so N parallel calls
// used to become N consecutive single-call model contents and N consecutive
// single-response contents. Gemini's documented function-calling rules require
// the parallel calls of one turn to sit in one content and the following
// response content to carry exactly as many functionResponse parts as there
// were calls. The captures (AGCAP-20260920-B, handoff-samples) contain no
// parallel-call sample, so this rests on Google's public documentation, not on
// an observed official request.
//
// Only runs made up entirely of functionCall parts (or entirely of
// functionResponse parts) merge. Text turns are never merged: two consecutive
// user or model messages are two turns, and joining them would rewrite the
// conversation. A call run and a response run under the same role (Gemini
// replays responses as role=model) never merge either.
func appendGeminiContent(contents []GeminiContent, role string, parts []GeminiPart) []GeminiContent {
	if n := len(contents); n > 0 && contents[n-1].Role == role {
		prev := contents[n-1].Parts
		if (allFunctionCalls(prev) && allFunctionCalls(parts)) || (allFunctionResponses(prev) && allFunctionResponses(parts)) {
			merged := make([]GeminiPart, 0, len(prev)+len(parts))
			merged = append(append(merged, prev...), parts...)
			contents[n-1].Parts = merged
			return contents
		}
	}
	return append(contents, GeminiContent{Role: role, Parts: parts})
}

func allFunctionCalls(parts []GeminiPart) bool {
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if part.FunctionCall == nil || part.FunctionResponse != nil || part.Text != "" || part.Thought || part.InlineData != nil {
			return false
		}
	}
	return true
}

func allFunctionResponses(parts []GeminiPart) bool {
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if part.FunctionResponse == nil || part.FunctionCall != nil || part.Text != "" || part.Thought || part.InlineData != nil {
			return false
		}
	}
	return true
}

func validateIntentBoundary(c CanonicalRequest, model string, intent RequestIntent) error {
	if intent == IntentAgent && (hasWebSearch(c.Tools) || hasImageGenerationTool(c.Tools)) {
		return errors.New("built-in search/image execution is not available inside an agent conversation; send a standalone request")
	}
	if intent != IntentImageGen && c.ImageConfig != nil {
		return errors.New("image configuration requires image_gen intent")
	}
	if intent == IntentImageGen || intent == IntentWebSearch {
		if intent == IntentImageGen && !IsImageModel(model) {
			return errors.New("image_gen requires an image-capable physical model")
		}
		users := 0
		for _, message := range c.Messages {
			if message.Role == "system" || message.Role == "developer" {
				continue
			}
			if message.Role != "user" {
				return fmt.Errorf("%s requires a standalone user request, not agent/tool history", intent)
			}
			users++
			for _, part := range message.Parts {
				if part.Kind == PartToolCall || part.Kind == PartToolResult || part.Kind == PartThinking {
					return fmt.Errorf("%s cannot replay agent/tool history", intent)
				}
			}
		}
		if users != 1 {
			return fmt.Errorf("%s requires exactly one user message; mixed/history requests are not automatically executed", intent)
		}
		for _, tool := range c.Tools {
			if intent == IntentWebSearch && !tool.WebSearch {
				return errors.New("mixed web search and function/image tools are not supported; send a standalone search")
			}
			if intent == IntentImageGen && !isImageGenerationTool(tool) {
				return errors.New("image_gen does not support other tools; they cannot be silently discarded")
			}
		}
		if c.MaxOutputTokens != 0 || c.Thinking != nil || c.Temperature != nil || c.TopP != nil || c.TopK != nil || len(c.StopSequences) != 0 || c.ToolChoice != nil {
			return fmt.Errorf("%s does not support agent generation controls (max tokens, thinking, sampling, stop or tool_choice)", intent)
		}
		return nil
	}
	if intent == IntentCheckpoint {
		if len(c.Tools) != 0 || c.ToolChoice != nil {
			return errors.New("checkpoint does not support tools")
		}

		if c.MaxOutputTokens != 0 || c.Thinking != nil || c.Temperature != nil || c.TopP != nil || c.TopK != nil || len(c.StopSequences) != 0 {
			return errors.New("checkpoint does not support max tokens, thinking, sampling or stop overrides")
		}
		for _, message := range c.Messages {
			for _, part := range message.Parts {
				if part.Kind == PartToolCall || part.Kind == PartToolResult {
					return errors.New("checkpoint cannot contain tool history")
				}
			}
		}
		return nil
	}
	if c.ToolChoice != nil {
		if !validFunctionCallingMode(c.ToolChoice.Mode) {
			return errors.New("invalid function calling mode")
		}
		if len(c.Tools) == 0 && c.ToolChoice.Mode != "NONE" {
			return errors.New("tool_choice requires function declarations")
		}
		if c.ToolChoice.Name != "" {
			found := false
			for _, tool := range c.Tools {
				if tool.Name == c.ToolChoice.Name {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("tool_choice names undeclared function %q", c.ToolChoice.Name)
			}
		}
	}
	return nil
}

func canonicalPartsToGeminiWithToolNames(parts []CanonicalPart, toolNames map[string]string) ([]GeminiPart, error) {
	out := make([]GeminiPart, 0, len(parts))
	for i, part := range parts {

		if part.Kind == PartUpstreamOnly {
			continue
		}
		gp := GeminiPart{Text: part.Text, Thought: part.Thought, ThoughtSignature: part.ThoughtSignature}
		switch part.Kind {
		case PartText:
		case PartThinking:
			gp.Thought = true
		case PartImage, PartVideo, PartAudio, PartDocument:
			media := part.Media
			if part.Kind == PartImage {
				media = part.Image
			}
			if err := validateInlineMedia(part.Kind, media); err != nil {
				return nil, fmt.Errorf("part %d: %w", i, err)
			}
			gp.InlineData = &GeminiInlineData{MimeType: media.MediaType, Data: media.Data}
		case PartToolCall:
			if part.ToolCall == nil || part.ToolCall.Name == "" || part.ToolCall.ID == "" {
				continue
			}
			args := part.ToolCall.Args
			if len(args) == 0 {
				return nil, fmt.Errorf("%w: part %d has no arguments", ErrUnknownToolCall, i)
			}
			if err := validateJSONValue(args); err != nil {
				return nil, fmt.Errorf("%w: part %d arguments: %v", ErrUnknownToolCall, i, err)
			}
			value, err := decodeJSONAny(args)
			if err != nil {
				return nil, fmt.Errorf("%w: part %d arguments: %v", ErrUnknownToolCall, i, err)
			}
			if toolNames != nil {
				if _, exists := toolNames[part.ToolCall.ID]; exists {
					continue
				}
				toolNames[part.ToolCall.ID] = part.ToolCall.Name
			}
			gp.FunctionCall = &GeminiFunctionCall{Name: part.ToolCall.Name, Args: value, ID: part.ToolCall.ID}
		case PartToolResult:
			if part.ToolResult == nil || part.ToolResult.ID == "" {
				continue
			}
			name, known := toolNames[part.ToolResult.ID]
			if !known || name == "" {
				continue
			}
			part.ToolResult.Name = name
			output, media, err := canonicalToolOutput(part.ToolResult)
			if err != nil {
				return nil, err
			}
			gp.FunctionResponse = &GeminiFunctionResponse{Name: name, ID: part.ToolResult.ID, Response: geminiToolResponsePayload(output, part.ToolResult.IsError), Parts: media}
		default:
			return nil, fmt.Errorf("%w: part %d kind %q", ErrUnknownContentType, i, part.Kind)
		}
		if gp.Text == "" && !gp.Thought && gp.InlineData == nil && gp.FunctionCall == nil && gp.FunctionResponse == nil && gp.ThoughtSignature == "" {

			continue
		}
		out = append(out, gp)
	}
	return out, nil
}

func canonicalToolOutput(result *CanonicalToolResult) (string, []GeminiPart, error) {
	if result == nil {
		return "", nil, errors.New("tool result is nil")
	}
	var texts []string
	var media []GeminiPart
	parts := result.Parts
	if len(parts) == 0 {
		if len(result.Output) == 0 {
			return "", nil, errors.New("tool result output is missing")
		}
		var text string
		if json.Unmarshal(result.Output, &text) == nil {
			texts = append(texts, text)
		} else if trimmed := bytes.TrimSpace(result.Output); bytes.Equal(trimmed, []byte("[]")) {

		} else {

			compact := &bytes.Buffer{}
			if err := json.Compact(compact, result.Output); err != nil {
				return "", nil, fmt.Errorf("tool result output: %w", err)
			}
			texts = append(texts, compact.String())
		}
	} else {
		for i, part := range parts {
			switch part.Kind {
			case PartText:
				texts = append(texts, part.Text)
			case PartImage, PartVideo, PartAudio, PartDocument:
				gm, err := canonicalPartsToGeminiWithToolNames([]CanonicalPart{part}, nil)
				if err != nil {
					return "", nil, fmt.Errorf("tool result part %d: %w", i, err)
				}
				media = append(media, gm[0])
			default:
				return "", nil, fmt.Errorf("tool result content cannot contain %q", part.Kind)
			}
		}
	}

	return strings.Join(texts, "\n"), media, nil
}

func decodeJSONAny(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func projectOrEmpty(project string) string { return project }

func newUUIDString() string {

	return uuid.New().String()
}
