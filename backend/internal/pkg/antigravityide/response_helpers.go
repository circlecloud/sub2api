// Adapted from narrafork-unified-gateway agcore/responses_transformer.go and
// agcore/account_status.go, revision 73149a380d95143181cb466bd6114fe8fd919105.
package antigravityide

import (
	"net/url"
	"strings"
)

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

const clientSystemSeparator = "\n\n"

func geminiInlineImageMarkdown(mimeType, data string) string {
	normalized := map[string]string{"png": "image/png", "jpeg": "image/jpeg", "webp": "image/webp", "gif": "image/gif"}[mimeToImageFormat(mimeType)]
	return "![image](data:" + normalized + ";base64," + data + ")"
}

func mimeToImageFormat(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0])) {
	case "", "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpeg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	default:
		return ""
	}
}

const TOSViolationReason = "TOS_VIOLATION"
const appealURLLinkTextKey = "appeal_url_link_text"

type AppealRequirement struct {
	URL      string
	LinkText string
}

func IsTOSViolationReason(reason string) bool {
	return strings.EqualFold(strings.TrimSpace(reason), TOSViolationReason)
}

var appealURLHosts = map[string]string{"forms.gle": "", "docs.google.com": "/forms/", "support.google.com": "/"}

func AllowedAppealURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > validationURLLimit || strings.ContainsAny(raw, "\x00\r\n\t \"'<>\\") {
		return ""
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil || parsed.Opaque != "" || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Port() != "" {
		return ""
	}
	prefix, ok := appealURLHosts[strings.ToLower(parsed.Hostname())]
	if !ok || (prefix != "" && !strings.HasPrefix(parsed.EscapedPath(), prefix)) {
		return ""
	}
	return raw
}
func appealRequirementFromMetadata(metadata map[string]any) *AppealRequirement {
	requirement := AppealRequirement{URL: AllowedAppealURL(metadataString(metadata, AppealURLMetadataKey)), LinkText: boundValidationText(metadataString(metadata, appealURLLinkTextKey))}
	if requirement == (AppealRequirement{}) {
		return nil
	}
	return &requirement
}
