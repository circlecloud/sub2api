// Adapted from narrafork-unified-gateway internal/shared/protocol/media.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"encoding/json"
	"fmt"
	"mime"
	"strings"
)

// DecodeBase64MediaSource decodes an Anthropic-style {source:{type:base64,...}}
// block into a media part.
func DecodeBase64MediaSource(kind PartKind, raw json.RawMessage) (CanonicalPart, error) {
	source, err := DecodeObject(raw)
	if err != nil {
		return CanonicalPart{}, fmt.Errorf("%s source: %w", kind, err)
	}
	typ, _ := StringField(source, "type")
	if typ != "base64" {
		// A remote source is refused rather than fetched. Fetching a caller-supplied
		// URL would make the gateway issue arbitrary outbound requests on the
		// caller's behalf (an SSRF surface reaching internal addresses), which is a
		// much larger change than accepting a media block.
		//
		// The message names the actual requirement because "source must be base64"
		// gave no hint that the URL form is understood-but-unsupported; the caller has
		// to inline the bytes and needs to be told so.
		if typ == "url" || typ == "file" {
			return CanonicalPart{}, fmt.Errorf("%s source type %q is not supported; inline the bytes as source.type=base64 (this gateway does not fetch remote media)", kind, typ)
		}
		return CanonicalPart{}, fmt.Errorf("%s source must be base64, got %q", kind, typ)
	}
	mediaType, _ := StringField(source, "media_type")
	data, _ := StringField(source, "data")
	return InlineMediaPart(kind, mediaType, data)
}

// InlineMediaPart builds a validated inline media part. Images keep using the
// Image field so existing encoders that only read Image are unaffected.
func InlineMediaPart(kind PartKind, mediaType, data string) (CanonicalPart, error) {
	media := &CanonicalMedia{MediaType: mediaType, Data: data}
	if err := ValidateInlineMedia(kind, media); err != nil {
		return CanonicalPart{}, err
	}
	if kind == PartImage {
		return CanonicalPart{Kind: kind, Image: media}, nil
	}
	return CanonicalPart{Kind: kind, Media: media}, nil
}

// ValidateInlineMedia enforces the kind/MIME boundary and base64 validity.
func ValidateInlineMedia(kind PartKind, media *CanonicalMedia) error {
	if media == nil || media.Data == "" {
		return fmt.Errorf("%s requires inline base64 data; remote URLs/files are not fetched", kind)
	}
	mediaType, _, err := mime.ParseMediaType(media.MediaType)
	if err != nil || mediaType == "" {
		return fmt.Errorf("invalid %s MIME type %q", kind, media.MediaType)
	}
	valid := false
	switch kind {
	case PartImage:
		valid = strings.HasPrefix(mediaType, "image/")
	case PartVideo:
		valid = strings.HasPrefix(mediaType, "video/")
	case PartAudio:
		valid = strings.HasPrefix(mediaType, "audio/")
	case PartDocument:
		// Keep the kind boundary (never accept image/audio/video as a document)
		// without hard-coding today's list of document application subtypes.
		valid = strings.HasPrefix(mediaType, "text/") || strings.HasPrefix(mediaType, "application/")
	}
	if !valid {
		return fmt.Errorf("MIME %q does not match %s media", media.MediaType, kind)
	}
	if err := ValidateBase64(media.Data); err != nil {
		return fmt.Errorf("invalid base64 %s: %w", kind, err)
	}
	return nil
}

// IsBuiltinWebSearchType reports whether a tool type names a provider-native web
// search rather than a client function.
//
// This duplicates channelproxy.IsBuiltinWebSearchTool rather than calling it, to
// keep this package free of channel dependencies. The two must agree; the
// prefix form covers Anthropic's versioned web_search_YYYYMMDD spellings.
func IsBuiltinWebSearchType(typ string) bool {
	return typ == "google_search" || typ == "web_search" || strings.HasPrefix(typ, "web_search_")
}

// HasWebSearch reports whether any declaration is a protocol-native web search.
func HasWebSearch(tools []CanonicalTool) bool {
	for _, tool := range tools {
		if tool.WebSearch {
			return true
		}
	}
	return false
}

// IsImageGenerationTool reports whether a declaration is the built-in image tool.
func IsImageGenerationTool(tool CanonicalTool) bool {
	return tool.Type == "image_generation" || tool.Type == "image_generation_preview"
}

// HasImageGenerationTool reports whether any declaration is the built-in image tool.
func HasImageGenerationTool(tools []CanonicalTool) bool {
	for _, tool := range tools {
		if IsImageGenerationTool(tool) {
			return true
		}
	}
	return false
}

// ValidateToolHistory normalizes replayed tool history in place.
//
// A call or result we cannot replay (wrong role, missing identity, duplicate id,
// orphan result) is dropped rather than failing the conversation: third-party
// clients replay truncated or converted tool history, and rejecting it is what
// produced 400 "tool call/result history is inconsistent" on otherwise ordinary
// multi-turn requests.
func ValidateToolHistory(r *CanonicalRequest) error {
	if r == nil {
		return nil
	}
	names := make(map[string]string)
	resultSeen := make(map[string]struct{})
	keptMessages := r.Messages[:0]
	for i := range r.Messages {
		message := r.Messages[i]
		keptParts := message.Parts[:0]
		for _, part := range message.Parts {
			if call := part.ToolCall; call != nil {
				if message.Role != "assistant" && message.Role != "model" {
					continue
				}
				if call.ID == "" || strings.TrimSpace(call.Name) == "" {
					continue
				}
				if _, exists := names[call.ID]; exists {
					continue
				}
				names[call.ID] = call.Name
				keptParts = append(keptParts, part)
				continue
			}
			if result := part.ToolResult; result != nil {
				name, exists := names[result.ID]
				if !exists || result.ID == "" {
					continue
				}
				if message.Role != "user" && message.Role != "tool" {
					continue
				}
				if _, alreadySeen := resultSeen[result.ID]; alreadySeen {
					// A duplicated result id cannot be represented as a second upstream
					// FunctionResponse for the same call. Keep the first result in wire
					// order and drop later replays rather than attaching them to the
					// first call again.
					continue
				}
				resultSeen[result.ID] = struct{}{}
				result.Name = name
				part.ToolResult = result
				keptParts = append(keptParts, part)
				continue
			}
			keptParts = append(keptParts, part)
		}
		if len(keptParts) == 0 {
			continue
		}
		message.Parts = keptParts
		keptMessages = append(keptMessages, message)
	}
	r.Messages = keptMessages
	return nil
}
