// Adapted from narrafork-unified-gateway internal/antigravity/agcore/replay_cipher.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide/internal/protocol"
)

// Signature carriers for the OpenAI wires (audit B3 / B4).
//
// Gemini mints an opaque thoughtSignature and attaches it to a part: the thought
// part, the final answer text part, or a functionCall part. Anthropic has a
// field for all three, and both OpenAI wires already carry function_call
// signatures, but neither OpenAI wire had anywhere to put a thought or answer
// signature, so they were lost on every replay.
//
// Responses has a standard field for exactly this kind of opaque replay state:
// reasoning.encrypted_content. We put the signature there behind a versioned,
// channel-private prefix that also names which part it signed:
//
//	agsig1:thought:<signature>   the reasoning item's own thinking
//	agsig1:text:<signature>      the answer text of the same assistant turn
//
// The signature bytes follow the prefix unchanged. It is upstream-minted data
// carried verbatim, not re-encoded and not invented, which is why this is a
// mapping rather than a forgery. Only values with our prefix are recognised on
// input; any other encrypted_content (e.g. a real OpenAI one) is still refused
// as encrypted-only history.
const (
	replayCipherVersion    = "agsig1:"
	replayCipherThoughtTag = "thought"
	replayCipherTextTag    = "text"
)

// decodeReplayCipher is the Hooks.DecodeReplayCipher of the Antigravity
// decoder. An empty signature after a valid prefix is not ours to replay.
func decodeReplayCipher(value string) (string, protocol.ReplayCipherTarget, bool) {
	rest, ok := strings.CutPrefix(value, replayCipherVersion)
	if !ok {
		return "", 0, false
	}
	tag, signature, ok := strings.Cut(rest, ":")
	if !ok || signature == "" {
		return "", 0, false
	}
	switch tag {
	case replayCipherThoughtTag:
		return signature, protocol.ReplayCipherThought, true
	case replayCipherTextTag:
		return signature, protocol.ReplayCipherText, true
	default:
		return "", 0, false
	}
}
