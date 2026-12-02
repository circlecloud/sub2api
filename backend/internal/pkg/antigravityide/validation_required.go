// Adapted from narrafork-unified-gateway internal/antigravity/agcore/validation_required.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"net/url"
	"strings"
)

// ValidationRequiredReason is the google.rpc.ErrorInfo reason observed in
// production on an unverified account. It is the authoritative judgement: the
// human-readable message beside it ("Verify your account to continue.") is
// provider wording and may change without notice.
const ValidationRequiredReason = "VALIDATION_REQUIRED"

// ErrorInfo.metadata keys carrying the verification (and ban-appeal)
// affordances.
const (
	ValidationURLMetadataKey  = "validation_url"
	validationURLLinkTextKey  = "validation_url_link_text"
	validationMessageKey      = "validation_error_message"
	validationLearnMoreURLKey = "validation_learn_more_url"
	// AppealURLMetadataKey belongs to the ToS-violation shape, not to
	// verification; it is parsed into UpstreamError.Appeal and checked against
	// AllowedAppealURL, never AllowedValidationURL.
	AppealURLMetadataKey = "appeal_url"
)

// validationMessageLimit bounds each presentation string. These are upstream
// text rendered in the admin UI; the observed values are a few dozen bytes.
const validationMessageLimit = 200

// validationURLLimit bounds the link. The production validation_url carries a
// long `plt=` token, so this is generous, but it must not be unbounded: the
// value reaches a JSON extra field and an admin page.
const validationURLLimit = 4096

// validationURLHosts is an exact-match allowlist. The URL is upstream-controlled
// text that the admin UI turns into a clickable button, so an unconstrained value
// is a phishing surface — that is the whole reason this allowlist exists rather
// than a scheme check alone.
//
// Exact hosts, not a ".google.com" suffix rule: a suffix rule also admits every
// storage/appspot/usercontent host under that domain, several of which serve
// attacker-supplied content.
var validationURLHosts = map[string]struct{}{
	"accounts.google.com":      {},
	"myaccount.google.com":     {},
	"support.google.com":       {},
	"policies.google.com":      {},
	"workspace.google.com":     {},
	"admin.google.com":         {},
	"cloud.google.com":         {},
	"console.cloud.google.com": {},
}

// IsValidationRequiredReason reports whether a structured RPC reason names the
// account-verification refusal. Comparison is case- and space-insensitive
// because the reason is upstream text even when its vocabulary is structured.
func IsValidationRequiredReason(reason string) bool {
	return strings.EqualFold(strings.TrimSpace(reason), ValidationRequiredReason)
}

// AllowedValidationURL returns raw when it is a link we are willing to show an
// operator, and "" otherwise. Rejection is silent by design: a URL that fails
// the allowlist must be treated as "no link was offered", never surfaced with a
// warning that an operator might click through anyway.
func AllowedValidationURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > validationURLLimit {
		return ""
	}

	if strings.ContainsAny(raw, "\x00\r\n\t \"'<>\\") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return ""
	}

	if !strings.EqualFold(parsed.Scheme, "https") {
		return ""
	}

	if parsed.User != nil {
		return ""
	}
	if parsed.Opaque != "" {
		return ""
	}
	if _, ok := validationURLHosts[strings.ToLower(parsed.Hostname())]; !ok {
		return ""
	}

	if parsed.Port() != "" {
		return ""
	}
	return raw
}

// boundValidationText trims and caps a presentation string. It intentionally
// does not attempt to sanitize markup: the admin UI renders these as text nodes,
// and a half-hearted sanitizer invites treating the value as safe elsewhere.
func boundValidationText(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	raw = strings.TrimSpace(raw)
	if len(raw) <= validationMessageLimit {
		return raw
	}

	cut := validationMessageLimit
	for cut > 0 && !isUTF8Start(raw[cut]) {
		cut--
	}
	return strings.TrimSpace(raw[:cut])
}

func isUTF8Start(b byte) bool {
	return b&0xC0 != 0x80
}

// validationRequirementFromMetadata builds the bounded requirement from an
// ErrorInfo.metadata map. It returns nil when nothing usable is present, so a
// non-verification ErrorInfo leaves UpstreamError.Validation nil.
//
// A rejected URL still yields a non-nil requirement when the reason itself said
// VALIDATION_REQUIRED: the account genuinely needs verification, and the caller
// must be able to say so without a link rather than report a different failure.
func validationRequirementFromMetadata(metadata map[string]any, reasonMatches bool) *ValidationRequirement {
	requirement := ValidationRequirement{
		URL:          AllowedValidationURL(metadataString(metadata, ValidationURLMetadataKey)),
		LinkText:     boundValidationText(metadataString(metadata, validationURLLinkTextKey)),
		Message:      boundValidationText(metadataString(metadata, validationMessageKey)),
		LearnMoreURL: AllowedValidationURL(metadataString(metadata, validationLearnMoreURLKey)),
	}
	if requirement == (ValidationRequirement{}) && !reasonMatches {
		return nil
	}
	if !reasonMatches && requirement.URL == "" {

		return nil
	}
	return &requirement
}

func metadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	value, _ := metadata[key].(string)
	return value
}
