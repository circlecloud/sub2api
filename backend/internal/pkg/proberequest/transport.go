package proberequest

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
)

var ErrUnsupportedTransport = errors.New("detection transport cannot enforce the physical request budget")

// Client creates a request-scoped view without changing a shared client. Its
// transport meters redirects as separate sends, using the same context budget.
func Client(client *http.Client, ctx context.Context) *http.Client {
	if !Enabled(ctx) {
		return client
	}
	if client == nil {
		client = http.DefaultClient
	}
	clone := *client
	clone.Transport = WrapTransport(client.Transport)
	return &clone
}

// WrapTransport meters the final HTTP sending boundary. Install this underneath
// protocol-fallback wrappers so every fallback must acquire separately.
func WrapTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if _, ok := base.(*budgetTransport); ok {
		return base
	}
	if wrapper, ok := base.(interface{ WithProbeRequestBudget() http.RoundTripper }); ok {
		return wrapper.WithProbeRequestBudget()
	}
	return &budgetTransport{base: base}
}

type budgetTransport struct{ base http.RoundTripper }

func (t *budgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !Enabled(req.Context()) {
		return t.base.RoundTrip(req)
	}
	base, ok := t.base.(*http.Transport)
	if !ok {
		// An opaque SDK transport may replay internally. Refuse it before a
		// send instead of reporting an unprovable physical-attempt count.
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("%w: %T", ErrUnsupportedTransport, t.base)
	}
	transport := base.Clone()
	// A fresh HTTP/1 connection prevents net/http's internal replay of a
	// request on a reused connection or after HTTP/2 GOAWAY/REFUSED_STREAM.
	transport.DisableKeepAlives = true
	transport.ForceAttemptHTTP2 = false
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	if transport.TLSClientConfig != nil {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	} else {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	defer transport.CloseIdleConnections()
	if err := Acquire(req.Context()); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	wire := req.Clone(req.Context())
	wire.GetBody = nil
	wire.Close = true
	resp, err := transport.RoundTrip(wire)
	ObserveResponse(req.Context(), resp)
	return resp, err
}
