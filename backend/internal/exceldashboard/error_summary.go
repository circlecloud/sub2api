package exceldashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

const errorBriefLimit = 256

var (
	errorBriefPayload      = regexp.MustCompile(`(?i)(?:\b(?:raw (?:request|response|body)|(?:request|response) body|payload)\s*[:=]\s*|(?:^|[\s:])(?:\{\s*(?:["}]|$)|\[\s*(?:["{\[\d\]-]|true\b|false\b|null\b|$)|map\[|<!doctype\s|<html\b))`)
	errorBriefCredentials  = regexp.MustCompile(`(?i)\b(?:bearer|basic|agentassertion)\s+[^\s"',;<>]+|\bsk-[a-z0-9_-]+|\beyJ[a-z0-9_-]*\.[a-z0-9_-]+\.[a-z0-9_-]+|://[^\s/@]+@`)
	errorBriefCookie       = regexp.MustCompile(`(?i)\b(?:set-cookie|cookie)\s*:\s*.*`)
	errorBriefQuotedSecret = regexp.MustCompile(`(?i)(\b(?:authorization|proxy-authorization|api[_-]?key|x-api-key|cookie|(?:access_|refresh_|id_|session_)?token|credential|jwt|secret|(?:client_secret|private_key)|password)["']?\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')`)
)

// errorBriefs is updated under the recorder lock while the request is live.
// The first failed HTTP status is held separately so a later diagnostic can
// supply the upstream reason.
type errorBriefs struct {
	local, upstream string
	upstreamStatus  int
	failedAttempt   int
}

func (b *errorBriefs) addDiagnostic(category ErrorCategory, stage, message string) {
	switch category {
	case ErrorCategoryResponseParse:
		if b.local == "" {
			b.local = errorBriefMessage(message)
		}
	case ErrorCategoryUpstream:
		if b.upstream == "" && stage != "upstream_status" {
			b.upstream = errorBriefMessage(message)
		}
	}
}

func (b *errorBriefs) observeStatus(attempt, status int) {
	if status >= http.StatusBadRequest && (b.upstreamStatus == 0 || attempt < b.failedAttempt) {
		b.upstreamStatus = status
		b.failedAttempt = attempt
	}
}

func (b errorBriefs) summary() []ErrorBrief {
	var items []ErrorBrief
	if b.local != "" {
		items = append(items, ErrorBrief{Source: "local", Message: b.local})
	}
	upstream := b.upstream
	if upstream == "" && b.upstreamStatus != 0 {
		upstream = "HTTP " + strconv.Itoa(b.upstreamStatus)
	}
	if upstream != "" {
		items = append(items, ErrorBrief{Source: "upstream", Message: upstream})
	}
	return items
}

func summarizeErrors(attempts []Attempt, diagnostics []Diagnostic) []ErrorBrief {
	var briefs errorBriefs
	for _, diagnostic := range diagnostics {
		briefs.addDiagnostic(diagnostic.Category, diagnostic.Stage, diagnostic.Message)
	}
	for i, attempt := range attempts {
		briefs.observeStatus(i+1, attempt.Status)
	}
	return briefs.summary()
}

// indexedErrorSummary reads only the fields needed for the index backfill.
func indexedErrorSummary(data []byte) ([]ErrorBrief, error) {
	var entry struct {
		Attempts []struct {
			Status int `json:"status"`
		} `json:"attempts"`
		Errors []struct {
			Category ErrorCategory `json:"category"`
			Stage    string        `json:"stage"`
			Message  string        `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, err
	}
	var briefs errorBriefs
	for _, diagnostic := range entry.Errors {
		briefs.addDiagnostic(diagnostic.Category, diagnostic.Stage, diagnostic.Message)
	}
	for i, attempt := range entry.Attempts {
		briefs.observeStatus(i+1, attempt.Status)
	}
	return briefs.summary(), nil
}

func encodeErrorSummary(summary []ErrorBrief) ([]byte, error) {
	if len(summary) == 0 {
		return nil, nil
	}
	return json.Marshal(summary)
}

func errorBriefMessage(message string) string {
	// Joined errors can span lines. A brief carries one reason and may skip a
	// cancellation or close notice to reach a failure on the next line.
	for line := range strings.SplitSeq(truncateUTF8(message, 4*errorBriefLimit), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || observationOnlyMessage(line) {
			continue
		}
		if bounds := errorBriefPayload.FindStringIndex(line); bounds != nil {
			line = strings.TrimRight(line[:bounds[0]], ":= \t")
		}
		line = errorBriefQuotedSecret.ReplaceAllString(line, "${1}[redacted]")
		line = errorBriefCookie.ReplaceAllString(line, "cookie: [redacted]")
		line = errorBriefCredentials.ReplaceAllString(line, "[redacted]")
		line = logredact.RedactTextExcludingKeys(line, []string{"code"}, "authorization", "proxy-authorization",
			"api_key", "api-key", "apikey", "x-api-key", "cookie", "token", "session_token", "credential", "jwt", "secret", "private_key")
		return strings.Clone(truncateUTF8(strings.ToValidUTF8(line, "�"), errorBriefLimit))
	}
	return ""
}

func observationOnlyMessage(message string) bool {
	for _, notice := range []string{context.Canceled.Error(), context.DeadlineExceeded.Error(), http.ErrBodyReadAfterClose.Error(), "body closed before reaching EOF"} {
		if message == notice || strings.HasSuffix(message, ": "+notice) {
			return true
		}
	}
	return false
}

func truncateUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	end := limit
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return strings.Clone(value[:end])
}
