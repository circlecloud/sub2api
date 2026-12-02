package exceldashboard

import (
	"encoding/json"
	"time"
)

const (
	ClientRequest    = "client_request"
	UpstreamRequest  = "upstream_request"
	UpstreamResponse = "upstream_response"
	ClientResponse   = "client_response"

	StateNotSent            = "not_sent"
	StateComplete           = "complete"
	StateEndedAfterTerminal = "ended_after_terminal"
	StateInterrupted        = "interrupted"
	StateShortWrite         = "short_write"
	StateUnavailable        = "unavailable"

	attributionExcel      = "excel"
	attributionPreRouting = "pre_routing_failure"

	allLimit   = 1000
	errorLimit = 300
)

// Summary is the index entry returned without reading diagnostic or body files.
type Summary struct {
	ID                   string       `json:"id"`
	RequestID            string       `json:"request_id"`
	Method               string       `json:"method"`
	Path                 string       `json:"path"`
	AccountID            int64        `json:"account_id"`
	AccountName          string       `json:"account_name"`
	Attribution          string       `json:"attribution"`
	StartedAt            time.Time    `json:"started_at"`
	FinishedAt           time.Time    `json:"finished_at"`
	Status               int          `json:"status"`
	HasError             bool         `json:"has_error"`
	ErrorCount           int          `json:"error_count"`
	AttemptCount         int          `json:"attempt_count"`
	Model                *string      `json:"model"`
	Stream               *bool        `json:"stream"`
	UpstreamStatus       *int         `json:"upstream_status"`
	ClientRequestSize    *int64       `json:"client_request_size"`
	UpstreamRequestSize  *int64       `json:"upstream_request_size"`
	UpstreamResponseSize *int64       `json:"upstream_response_size"`
	ClientResponseSize   *int64       `json:"client_response_size"`
	CaptureState         *string      `json:"capture_state"`
	DiagnosticStages     []string     `json:"diagnostic_stages"`
	ErrorSummary         []ErrorBrief `json:"error_summary,omitempty"`
}

// ErrorBrief gives the first useful error reason from a confirmed source.
type ErrorBrief struct {
	Source  string `json:"source"`
	Message string `json:"message"`
}

// Body describes what the gateway observed and how much it could save.
type Body struct {
	State           string `json:"state"`
	Size            int64  `json:"size"`
	StoredSize      int64  `json:"stored_size"`
	ContentType     string `json:"content_type"`
	ContentEncoding string `json:"content_encoding,omitempty"`
	Error           string `json:"error,omitempty"`
}

type Attempt struct {
	Number   int    `json:"number"`
	Kind     string `json:"kind"`
	Method   string `json:"method"`
	URL      string `json:"url"`
	Status   int    `json:"status"`
	Error    string `json:"error,omitempty"`
	Request  Body   `json:"request"`
	Response Body   `json:"response"`
}

// Tool records either the configuration sent with an attempt or an observed call.
type Tool struct {
	Attempt    int    `json:"attempt"`
	Name       string `json:"name,omitempty"`
	CallID     string `json:"call_id,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	ToolChoice any    `json:"tool_choice,omitempty"`
	Parallel   *bool  `json:"parallel,omitempty"`
	Catalog    any    `json:"catalog,omitempty"`
	Bindings   any    `json:"bindings,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	Raw        any    `json:"raw,omitempty"`
	Arguments  any    `json:"arguments,omitempty"`
	Schema     any    `json:"schema,omitempty"`
}

// ErrorCategory identifies confirmed business failures independently of capture
// completeness. Unknown diagnostics remain visible without entering error views.
type ErrorCategory string

const (
	ErrorCategoryUnknown       ErrorCategory = ""
	ErrorCategoryUpstream      ErrorCategory = "upstream"
	ErrorCategoryResponseParse ErrorCategory = "response_parse"
)

// Error is an individual error reported at its source in the gateway.
type Error struct {
	Attempt  int
	Stage    string
	Category ErrorCategory
	Err      error
	Input    any
	ToolName string
	CallID   string
	Path     string
	Expected any
	Actual   any
	Offset   int64
	Schema   any
}

type Diagnostic struct {
	Attempt  int             `json:"attempt"`
	Stage    string          `json:"stage"`
	Category ErrorCategory   `json:"category,omitempty"`
	Message  string          `json:"message"`
	Chain    []string        `json:"chain"`
	Input    json.RawMessage `json:"input,omitempty"`
	ToolName string          `json:"tool_name,omitempty"`
	CallID   string          `json:"call_id,omitempty"`
	Path     string          `json:"path,omitempty"`
	Expected json.RawMessage `json:"expected,omitempty"`
	Actual   json.RawMessage `json:"actual,omitempty"`
	Offset   int64           `json:"offset,omitempty"`
	Schema   json.RawMessage `json:"schema,omitempty"`
}

type Detail struct {
	Summary
	ClientRequest  Body              `json:"client_request"`
	ClientResponse Body              `json:"client_response"`
	Attempts       []Attempt         `json:"attempts"`
	Tools          []json.RawMessage `json:"tools"`
	Errors         []Diagnostic      `json:"errors"`
}

type Page struct {
	Items      []Summary `json:"items"`
	Total      int       `json:"total"`
	Page       int       `json:"page"`
	PageSize   int       `json:"page_size"`
	TotalPages int       `json:"total_pages"`
}

type record struct {
	Detail
	Files map[string]string `json:"files"`
	kind  CaptureKind
}
