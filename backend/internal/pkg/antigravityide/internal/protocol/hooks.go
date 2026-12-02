// Adapted from narrafork-unified-gateway internal/shared/protocol/hooks.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"encoding/json"
	"fmt"
)

// Hooks supplies the decisions that are upstream policy rather than client
// protocol. A channel builds one Decoder with its own hooks; the protocol parsing
// itself is identical for every channel.
//
// Every field is optional. The zero Hooks decodes all three protocols with
// upstream-neutral defaults: no model is an image model, all image aspect/size
// values are accepted, and client thinking controls are preserved. A channel that
// needs different behaviour says so explicitly rather than inheriting another
// channel's rules.
type Hooks struct {
	// UpstreamName names the upstream in "not supported by X" rejections. It is
	// operator-facing text, so an empty value falls back to "this upstream".
	UpstreamName string

	// IsImageModel reports whether a model ID selects image generation. It decides
	// the default request intent and which generation defaults are accepted.
	IsImageModel func(model string) bool

	// ValidateImageConfig checks aspect ratio and resolution against what the
	// upstream actually accepts. Nil accepts any value the client sent.
	ValidateImageConfig func(config *ImageConfig) error

	// ValidateWebSearchOptions rejects native web-search options the upstream
	// cannot express. Nil applies RejectWebSearchOptions with a neutral subject.
	ValidateWebSearchOptions func(obj map[string]json.RawMessage) error

	// StripRequestThinkingControls reports whether top-level thinking controls must
	// be removed before protocol validation, given the physical model. Gemini
	// carries its thinking tier in the model ID, so the client's controls are not
	// merely ignored downstream: they must not reach a protocol parser that would
	// reject a disabled, malformed or unknown value.
	StripRequestThinkingControls func(physicalModel string) bool

	// ResolvePhysicalModel maps the client model plus the caller's hint to the
	// final upstream model. Nil prefers the hint and falls back to the body.
	ResolvePhysicalModel func(clientModel, hint string) string

	// PreserveChatSystemPosition keeps a Chat Completions system/developer
	// message that appears AFTER the first non-system message in place, as a
	// CanonicalMessage{Role:"system"} (the shape the Responses decoder already
	// produces for in-input system items). Leading system messages always go to
	// CanonicalRequest.System.
	//
	// It is opt-in because the effect is channel-specific: an encoder that treats
	// every non-assistant message as a user turn would render a mid-conversation
	// system instruction as user speech — the injection-misjudgement incident
	// recorded in cursor's canonical_protocol.go. The zero value hoists every
	// system message into System, the historical behaviour.
	PreserveChatSystemPosition bool

	// DecodeReplayCipher recognises a Responses reasoning item's
	// `encrypted_content` that THIS channel minted as a carrier for an opaque
	// upstream signature, and returns the signature and which part it belongs
	// to. ok=false means "not ours": the value is ignored exactly as before, and
	// an encrypted-only reasoning item is still refused.
	//
	// Nil (the zero value, and what grok and cursor use) recognises nothing, so
	// their decoding is byte-for-byte unchanged. The recognition rule (a
	// channel-private prefix) lives in the channel, not here: the shared parser
	// must not know one upstream's carrier format.
	DecodeReplayCipher func(encryptedContent string) (signature string, target ReplayCipherTarget, ok bool)

	// ReadChatMessageSignature reads two non-standard Chat Completions
	// assistant-message fields back into the IR: `signature` goes on the
	// message's last text part and `reasoning_signature` on its
	// reasoning_content thinking part. They are the replay half of a channel
	// that emits upstream signatures on content / reasoning deltas, in the same
	// spirit as the existing tool_calls[].signature extension.
	//
	// The zero value (grok, cursor) ignores both fields, exactly as before.
	ReadChatMessageSignature bool

	// Finalize runs after the protocol body, shared extensions and tool history
	// have been decoded. It is where a channel resolves the request intent for its
	// physical model and enforces boundaries it alone knows about. It may mutate r
	// (in practice: r.Intent). obj is the original request object, for rejecting
	// top-level parameters that are invalid for the resolved intent.
	Finalize func(obj map[string]json.RawMessage, r *CanonicalRequest, physicalModel string) error
}

// ReplayCipherTarget says which part of the replayed assistant turn a signature
// recovered by Hooks.DecodeReplayCipher belongs to.
type ReplayCipherTarget int

const (
	// ReplayCipherThought: the signature rode a thought part; it goes back on
	// the reasoning item's own thinking part.
	ReplayCipherThought ReplayCipherTarget = iota + 1
	// ReplayCipherText: the signature rode an answer text part; it goes back on
	// the last text part of the same assistant turn.
	ReplayCipherText
)

func (h Hooks) decodeReplayCipher(value string) (string, ReplayCipherTarget, bool) {
	if h.DecodeReplayCipher == nil || value == "" {
		return "", 0, false
	}
	return h.DecodeReplayCipher(value)
}

// defaultUpstreamName is used when a channel did not name itself. It is a
// neutral subject rather than a guess, so an operator-facing rejection never
// claims the wrong component refused.
const defaultUpstreamName = "this upstream"

func orDefaultUpstreamName(name string) string {
	if name == "" {
		return defaultUpstreamName
	}
	return name
}

func (h Hooks) upstreamName() string {
	return orDefaultUpstreamName(h.UpstreamName)
}

func (h Hooks) isImageModel(model string) bool {
	if h.IsImageModel == nil {
		return false
	}
	return h.IsImageModel(model)
}

func (h Hooks) validateWebSearchOptions(obj map[string]json.RawMessage) error {
	if h.ValidateWebSearchOptions == nil {
		return RejectWebSearchOptions(obj, h.upstreamName())
	}
	return h.ValidateWebSearchOptions(obj)
}

func (h Hooks) resolvePhysicalModel(clientModel, hint string) string {
	if h.ResolvePhysicalModel == nil {
		if hint != "" {
			return hint
		}
		return clientModel
	}
	return h.ResolvePhysicalModel(clientModel, hint)
}

// RejectWebSearchOptions rejects the native web-search options an upstream with a
// single fixed search configuration cannot express. Accepting client
// filters/location/limits while silently discarding them would claim a guarantee
// the upstream request cannot make.
//
// subject names what cannot honour the option, since that is the part an operator
// needs ("the standalone executor", "this upstream").
func RejectWebSearchOptions(obj map[string]json.RawMessage, subject string) error {
	for _, key := range []string{"max_uses", "allowed_domains", "blocked_domains", "user_location", "search_context_size", "filters", "external_web_access"} {
		if _, exists := obj[key]; exists {
			return fmt.Errorf("web search option %s is not supported by %s", key, subject)
		}
	}
	return nil
}

// Decoder decodes client protocols into the canonical IR under one channel's
// hooks. It holds no request state and is safe for concurrent use.
type Decoder struct {
	hooks Hooks
}

// NewDecoder returns a Decoder using hooks. The zero Hooks is valid.
func NewDecoder(hooks Hooks) *Decoder {
	return &Decoder{hooks: hooks}
}
