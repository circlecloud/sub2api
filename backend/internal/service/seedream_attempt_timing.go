package service

import (
	"crypto/tls"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"
)

// seedreamAttemptTiming uses Seedream's provider-specific timing contract:
// first byte and first latency both measure TLS readiness, independently of
// upstream body reads. Seedream does not record a stream-event latency.
// Reused HTTPS connections have no new handshake: GotConn is their readiness
// boundary. Plain HTTP and transports without trace evidence leave it unknown.
type seedreamAttemptTiming struct {
	mu         sync.Mutex
	start      time.Time
	handshakes map[string]time.Time
	ready      time.Time
}

func traceSeedreamAttempt(req *http.Request, account *Account, start time.Time) (*http.Request, *seedreamAttemptTiming) {
	if account == nil || !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream) {
		return req, nil
	}
	t := &seedreamAttemptTiming{start: start, handshakes: make(map[string]time.Time)}
	trace := &httptrace.ClientTrace{
		GetConn: func(string) {
			t.mu.Lock()
			// Transport replay must not retain the previous connection's timing.
			t.ready = time.Time{}
			clear(t.handshakes)
			t.mu.Unlock()
		},
		TLSHandshakeDone: func(state tls.ConnectionState, err error) {
			at := time.Now()
			if err != nil {
				return
			}
			key := seedreamTLSConnectionKey(state)
			if key == "" {
				return
			}
			t.mu.Lock()
			t.handshakes[key] = at
			t.mu.Unlock()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			at := time.Now()
			t.mu.Lock()
			defer t.mu.Unlock()
			t.ready = time.Time{}
			if req.URL.Scheme != "https" {
				return
			}
			conn, ok := info.Conn.(interface{ ConnectionState() tls.ConnectionState })
			if !ok {
				return
			}
			state := conn.ConnectionState()
			if !state.HandshakeComplete {
				return
			}
			if info.Reused {
				t.ready = at
				return
			}
			// Match the actual selected connection, not a proxy TLS handshake or
			// a concurrent speculative dial. Exporter output is connection-specific.
			t.ready = t.handshakes[seedreamTLSConnectionKey(state)]
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace)), t
}

func seedreamTLSConnectionKey(state tls.ConnectionState) string {
	if !state.HandshakeComplete {
		return ""
	}
	key, err := state.ExportKeyingMaterial("sub2api-seedream-timing", nil, 32)
	if err != nil {
		return ""
	}
	return string(key)
}

func (t *seedreamAttemptTiming) firstByte() *int {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ready.IsZero() {
		return nil
	}
	value := int(t.ready.Sub(t.start).Milliseconds())
	return &value
}

func (t *seedreamAttemptTiming) applyImageTiming(result *OpenAIImageResult) {
	if t == nil || result == nil {
		return
	}
	result.FirstByteMs = t.firstByte()
	result.FirstTokenMs = result.FirstByteMs
	result.StreamFirstEventMs = nil
}

func (t *seedreamAttemptTiming) applyOpenAITiming(result *OpenAIForwardResult) {
	if t == nil || result == nil {
		return
	}
	result.FirstByteMs = t.firstByte()
	result.FirstTokenMs = result.FirstByteMs
	result.StreamFirstEventMs = nil
}
