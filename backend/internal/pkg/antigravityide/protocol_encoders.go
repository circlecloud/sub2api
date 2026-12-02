// Adapted from narrafork-unified-gateway internal/antigravity/agcore/protocol_encoders.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide/internal/protocol"
)

// Per-protocol encoding decisions for the canonical IR -> Gemini v1internal
// encoder.
//
// The three client protocols already decode into one CanonicalRequest, and most
// of what happens next is an UPSTREAM fact that must not vary with the client
// wire: the envelope, labels/sessionId/requestId, thinking budgets and output
// limits, signature replay, the official system prompt, schema cleaning, media
// and intent validation, the one-declaration-per-tool shape, and the absence of
// safetySettings. Those live in canonicalToGemini and its helpers and are called
// exactly once, whatever the protocol. Copying them per protocol is how this
// repository has drifted before (see the signature replay and pricing DTO
// incidents in CLAUDE.md), so they are deliberately NOT part of this interface.
//
// What IS per protocol is the small set of places where the three client
// protocols mean different things by the same IR shape:
//
//   - where a system/developer message found inside the conversation belongs
//     (Gemini has a single systemInstruction, so only an opening system block
//     can be merged into it without moving it in time);
//   - how the client's tool_choice maps to a Gemini function-calling mode (kept
//     identical across protocols; a missing or explicit "auto" choice sends no
//     toolConfig at all, matching the official client, and this is the one
//     place it would change per protocol).
//
// Everything else a protocol "encodes" is already expressed by the IR parts, and
// an independent part mapper per protocol would be three copies of the same
// switch waiting to disagree.
type protocolEncoder interface {
	// name identifies the encoder in errors and tests.
	name() ClientProtocol
	// placeSystemMessage decides where a system/developer-role message of the
	// conversation goes. leading is true when no non-system message precedes it.
	placeSystemMessage(leading bool, intent RequestIntent) systemPlacement
	// functionCallingConfig maps the client's tool choice onto Gemini's
	// function-calling config. choice may be nil.
	functionCallingConfig(choice *CanonicalToolChoice) *GeminiFunctionCallingConfig
}

type systemPlacement int

const (
	// systemIntoInstruction appends the message to systemInstruction.
	systemIntoInstruction systemPlacement = iota
	// systemInPlaceAsUser keeps the message at its position as user text.
	systemInPlaceAsUser
)

// encoderForProtocol dispatches on canonical.Protocol. An empty protocol is a
// hand-built IR (tests, probes, legacy callers) and keeps the historical
// Anthropic semantics, which were the only semantics before this split. An
// unrecognised non-empty value is refused rather than silently encoded under
// some other protocol's rules.
func encoderForProtocol(p ClientProtocol) (protocolEncoder, error) {
	if p == "" {
		return anthropicEncoder{}, nil
	}
	switch protocol.NormalizeProtocol(p) {
	case ProtocolAnthropic:
		return anthropicEncoder{}, nil
	case ProtocolOpenAIChat:
		return openAIChatEncoder{}, nil
	case ProtocolOpenAIResponses:
		return openAIResponsesEncoder{}, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedClientProtocol, p)
	}
}

// anthropicEncoder: Anthropic has a top-level system field; a role:"system"
// message inside messages is a non-standard extension the decoder tolerates.
// Its historical handling (merge into systemInstruction) is kept unchanged —
// B11 in the audit concerns Chat/Responses only.
type anthropicEncoder struct{}

func (anthropicEncoder) name() ClientProtocol { return ProtocolAnthropic }
func (anthropicEncoder) placeSystemMessage(bool, RequestIntent) systemPlacement {
	return systemIntoInstruction
}
func (anthropicEncoder) functionCallingConfig(choice *CanonicalToolChoice) *GeminiFunctionCallingConfig {
	return sharedFunctionCallingConfig(choice)
}

// openAIChatEncoder: in Chat Completions a system/developer message is an
// ordinary conversation entry with a position. The shared decoder currently
// hoists every such message into CanonicalRequest.System, so no system message
// reaches this encoder and the position is already lost before agcore sees it
// (recorded as a follow-up that needs a shared-decoder change). The placement
// rule is still the positional one so that the decoder fix alone completes B11.
type openAIChatEncoder struct{}

func (openAIChatEncoder) name() ClientProtocol { return ProtocolOpenAIChat }
func (openAIChatEncoder) placeSystemMessage(leading bool, intent RequestIntent) systemPlacement {
	return openAIPositionalSystemPlacement(leading, intent)
}
func (openAIChatEncoder) functionCallingConfig(choice *CanonicalToolChoice) *GeminiFunctionCallingConfig {
	return sharedFunctionCallingConfig(choice)
}

// openAIResponsesEncoder: `instructions` is the system prompt (already in
// CanonicalRequest.System); developer/system items inside `input` keep their
// sequence position in the IR, so the positional rule applies directly.
type openAIResponsesEncoder struct{}

func (openAIResponsesEncoder) name() ClientProtocol { return ProtocolOpenAIResponses }
func (openAIResponsesEncoder) placeSystemMessage(leading bool, intent RequestIntent) systemPlacement {
	return openAIPositionalSystemPlacement(leading, intent)
}
func (openAIResponsesEncoder) functionCallingConfig(choice *CanonicalToolChoice) *GeminiFunctionCallingConfig {
	return sharedFunctionCallingConfig(choice)
}

// openAIPositionalSystemPlacement merges only an OPENING system/developer block
// into systemInstruction. One inserted mid-conversation ("from now on answer in
// French") applies from that point on; hoisting it to the front would make it
// govern turns that happened before it was said. Gemini has no mid-conversation
// system role, so it stays in place as user text, verbatim — no wrapper or
// marker is invented around it.
//
// Standalone intents (image_gen / web_search / checkpoint) keep hoisting: they
// are validated as "exactly one user message", and turning a trailing system
// note into a second user turn would change what those single-shot requests are.
func openAIPositionalSystemPlacement(leading bool, intent RequestIntent) systemPlacement {
	if leading || intent != IntentAgent {
		return systemIntoInstruction
	}
	return systemInPlaceAsUser
}

// sharedFunctionCallingConfig is the tool_choice mapping shared by all three
// encoders (M2 in the encoder audit, decided).
//
// No choice AND an explicit "auto" both return nil, and the caller then omits
// toolConfig entirely. That is what the official client sends today:
// AGCAP-20261102-B has 30/30 agent requests with function declarations and no
// toolConfig, across 45 successful functionCall/functionResponse round trips.
// (An earlier capture, AGCAP-20260920-B, showed toolConfig.mode=VALIDATED on
// 7/7 requests; that shape is superseded.) "auto" lets the model decide whether
// to call a tool, which is also Gemini's default without a toolConfig, so
// omitting it loses no meaning. The modes that DO carry meaning are kept
// verbatim: required/any → ANY, a named function → ANY + allowedFunctionNames,
// none → NONE, and a client that explicitly asks for VALIDATED still gets it.
func sharedFunctionCallingConfig(choice *CanonicalToolChoice) *GeminiFunctionCallingConfig {
	if choice == nil || (choice.Mode == "AUTO" && choice.Name == "") {
		return nil
	}
	config := &GeminiFunctionCallingConfig{Mode: choice.Mode}
	if choice.Name != "" {
		config.AllowedFunctionNames = []string{choice.Name}
	}
	return config
}

// geminiFunctionTools builds the tools array with ONE functionDeclaration per
// element. The official client sends 14-17 tools elements each holding a single
// declaration; packing every declaration into tools[0] is a shape only this
// proxy produced. The declarations, their order and their cleaned schemas are
// unchanged, so this is structure only. Upstream fact, hence shared.
func geminiFunctionTools(tools []CanonicalTool) ([]GeminiToolDeclaration, error) {
	out := make([]GeminiToolDeclaration, 0, len(tools))
	for _, tool := range tools {
		if strings.TrimSpace(tool.Name) == "" {
			return nil, errors.New("tool name is required")
		}
		schema, _ := deepCopy(tool.InputSchema).(map[string]any)
		if schema != nil {
			DeepCleanUndefined(schema)
			schema = CleanJSONSchema(schema)
		}
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, GeminiToolDeclaration{FunctionDeclarations: []GeminiFunctionDecl{{Name: tool.Name, Description: tool.Description, Parameters: schema}}})
	}
	return out, nil
}

// geminiToolResponsePayload builds functionResponse.response. Gemini's
// documented convention is an "output" key for a result and an "error" key for
// a failure, so a failed tool call (Anthropic tool_result.is_error) is carried
// as {"error": ...}. Previously is_error only chose between two canned sentences
// when the output was empty and was otherwise dropped, so the model could not
// tell a failed tool from a successful one.
func geminiToolResponsePayload(output string, isError bool) map[string]any {
	if isError {
		return map[string]any{"error": output}
	}
	return map[string]any{"output": output}
}
