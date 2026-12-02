// Adapted from narrafork-unified-gateway internal/antigravity/agcore/grounding.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxGroundingSources = 50

// GroundingCitation is a Responses URL annotation. Offsets refer to characters
// in the emitted output_text, not to byte offsets in Google's original parts.
type GroundingCitation struct {
	Type       string `json:"type"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	StartIndex int    `json:"start_index"`
	EndIndex   int    `json:"end_index"`
}

func safeGroundingURL(raw string) (string, bool) {
	if len(raw) > 4096 || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.Contains(raw, "\\") {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	return u.String(), true
}

func groundingTitle(raw string) string {
	// Bound work and allocations before normalization: Fields/Join/[]rune on
	// an upstream title can allocate hundreds of MiB before an output truncate.
	const maxTitleRunes, maxScanBytes = 256, 4096
	var out strings.Builder
	out.Grow(maxTitleRunes)
	count, space := 0, false
	for i, r := range raw {
		if i >= maxScanBytes || count >= maxTitleRunes {
			break
		}
		if unicode.IsSpace(r) {
			space = count > 0
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if space {
			out.WriteByte(' ')
			count++
			space = false
		}
		if count >= maxTitleRunes {
			break
		}
		out.WriteRune(r)
		count++
	}
	title := strings.TrimSpace(out.String())
	if title == "" {
		return "Source"
	}
	return title
}

func groundingMarkdownTitle(title string) string {
	return strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_", "`", "\\`", "<", "&lt;", ">", "&gt;").Replace(title)
}

// groundingTextAndCitations emits a bounded source list, never the upstream HTML
// searchEntryPoint. Citations point at their source-list entries: guessing a
// mapping from Google's UTF-8 part offsets into transformed/filtered text would
// attach sources to the wrong claim. Invalid links are omitted, not followed.
func groundingTextAndCitations(grounding *GeminiGroundingMetadata, offset int) (string, []GroundingCitation) {
	if grounding == nil {
		return "", nil
	}
	var out strings.Builder
	var citations []GroundingCitation
	seen := make(map[string]bool)
	position := offset
	for _, chunk := range grounding.GroundingChunks {
		if len(citations) >= maxGroundingSources {
			break
		}
		if chunk.Web == nil {
			continue
		}
		uri, ok := safeGroundingURL(chunk.Web.URI)
		if !ok || seen[uri] {
			continue
		}
		seen[uri] = true
		if len(citations) == 0 {
			const heading = "\n\nSources:\n"
			out.WriteString(heading)
			position += len(heading)
		} else {
			out.WriteByte('\n')
			position++
		}
		title := groundingTitle(chunk.Web.Title)

		destination := strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E").Replace(uri)
		line := fmt.Sprintf("[%d] [%s](%s)", len(citations)+1, groundingMarkdownTitle(title), destination)
		out.WriteString(line)
		end := position + utf8.RuneCountInString(line)
		citations = append(citations, GroundingCitation{Type: "url_citation", URL: uri, Title: title, StartIndex: position, EndIndex: end})
		position = end
	}
	return out.String(), citations
}
