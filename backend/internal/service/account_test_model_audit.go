package service

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/tidwall/gjson"
)

// accountTestResponseTerminal keeps account tests on the same completion policy
// regardless of whether the upstream response also contains model metadata.
func accountTestResponseTerminal(payload []byte) (bool, string) {
	kind := gjson.GetBytes(payload, "type").String()
	status := gjson.GetBytes(payload, "response.status").String()
	for _, path := range []string{"error", "response.error"} {
		value := gjson.GetBytes(payload, path)
		if value.Exists() && value.Type != gjson.Null {
			return false, "response_error"
		}
	}
	switch {
	case kind == "response.cancelled" || status == "cancelled":
		return false, "cancelled"
	case kind == "response.incomplete" || status == "incomplete":
		return false, "response_incomplete"
	case kind == "response.failed" || kind == "response.error" || kind == "error" || status == "failed":
		return false, "response_error"
	}
	completed := kind == "response.completed" || kind == "response.done"
	if completed && status != "" && status != "completed" {
		return false, "response_incomplete"
	}
	return completed, ""
}

type accountTestModelAuditKey struct{}
type accountTestModelAudit struct {
	mu        sync.Mutex
	requested string
	platform  string
	sent      string
	observer  upstreamResponseModelObserver
	usage     IntelligenceUsage
}

// The transport observes the final serialized request, not the picker or mapping.
// It is request-scoped and never changes headers, payloads or response bytes.
type accountTestAuditTransport struct{ HTTPUpstream }

func (s *AccountTestService) accountTestHTTPUpstream() HTTPUpstream {
	return accountTestAuditTransport{s.httpUpstream}
}
func (t accountTestAuditTransport) Do(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
	rememberAccountTestDiagnosticProxy(req, proxy)
	return observeAccountTestExchange(req, func() (*http.Response, error) { return t.HTTPUpstream.Do(req, proxy, id, concurrency) })
}
func (t accountTestAuditTransport) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	rememberAccountTestDiagnosticProxy(req, proxy)
	return observeAccountTestExchange(req, func() (*http.Response, error) { return t.HTTPUpstream.DoWithTLS(req, proxy, id, concurrency, profile) })
}
func observeAccountTestExchange(req *http.Request, send func() (*http.Response, error)) (*http.Response, error) {
	return observeAccountTestDiagnostics(req, func() (*http.Response, error) {
		resp, err := observeAccountTestModelExchange(req, send)
		proberequest.ObserveResponse(req.Context(), resp)
		return resp, err
	})
}
func observeAccountTestModelExchange(req *http.Request, send func() (*http.Response, error)) (*http.Response, error) {
	audit, _ := req.Context().Value(accountTestModelAuditKey{}).(*accountTestModelAudit)
	if audit == nil {
		return send()
	}
	// Follow-up downloads/polls do not replace the generation request.
	if req.Method == http.MethodPost {
		audit.mu.Lock()
		audit.sent = ""
		audit.observer = upstreamResponseModelObserver{}
		audit.usage = IntelligenceUsage{}
		if req.GetBody != nil {
			if body, err := req.GetBody(); err == nil {
				payload, err := io.ReadAll(io.LimitReader(body, 16<<20))
				_ = body.Close()
				if err == nil {
					audit.sent = firstValidTrimmedGJSONString(payload, "model")
				}
			}
		}
		// Native Gemini/Vertex carry their model in the URL rather than JSON.
		if audit.sent == "" {
			if _, model, ok := strings.Cut(req.URL.Path, "/models/"); ok {
				audit.sent = strings.SplitN(model, ":", 2)[0]
			}
		}
		audit.mu.Unlock()
	}
	return observeAccountTestModelResponse(req, send)
}

func observeAccountTestModelResponse(req *http.Request, send func() (*http.Response, error)) (*http.Response, error) {
	audit, _ := req.Context().Value(accountTestModelAuditKey{}).(*accountTestModelAudit)
	resp, err := send()
	if audit != nil && err == nil && resp != nil && resp.Body != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		resp.Body = &accountTestAuditBody{ReadCloser: resp.Body, mu: &audit.mu, observer: &audit.observer, usage: &audit.usage, sse: strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")}
	}
	return resp, err
}

// Bounded passive parsing also works with providers that omit Content-Type.
// Observe before returning each read, so test_complete includes terminal models.
type accountTestAuditBody struct {
	io.ReadCloser
	mu       *sync.Mutex
	observer *upstreamResponseModelObserver
	usage    *IntelligenceUsage
	pending  []byte
	event    string
	sse      bool
	overflow bool
}

func (b *accountTestAuditBody) observe(payload []byte) {
	event := firstValidTrimmedGJSONString(payload, "type")
	if event == "" {
		event = b.event
	}
	b.observer.ObserveOpenAI(payload, event)
	b.observer.ObserveAnthropic(payload)
	b.observer.ObserveGemini(payload)
	if b.usage != nil {
		intelligenceTextUsage(payload, b.usage)
	}
}
func (b *accountTestAuditBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ch := range p[:n] {
		if ch == '\n' && (b.sse || bytes.HasPrefix(bytes.TrimSpace(b.pending), []byte("data:")) || bytes.HasPrefix(bytes.TrimSpace(b.pending), []byte("event:")) || bytes.HasPrefix(bytes.TrimSpace(b.pending), []byte(":"))) {
			b.sse = true
			line := strings.TrimSpace(string(b.pending))
			if !b.overflow {
				if strings.HasPrefix(line, "event:") {
					b.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				}
				if strings.HasPrefix(line, "data:") {
					b.observe([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))))
				}
				if line == "" {
					b.event = ""
				}
			}
			b.pending = b.pending[:0]
			b.overflow = false
		} else if len(b.pending) < 2<<20 {
			b.pending = append(b.pending, ch)
		} else {
			b.overflow = true
		}
	}
	if err != nil && !b.overflow {
		payload := bytes.TrimSpace(b.pending)
		if bytes.HasPrefix(payload, []byte("data:")) {
			payload = bytes.TrimSpace(bytes.TrimPrefix(payload, []byte("data:")))
		}
		if gjson.ValidBytes(payload) {
			b.observe(payload)
		}
	}
	return n, err
}
