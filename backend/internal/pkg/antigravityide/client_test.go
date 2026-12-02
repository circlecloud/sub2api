package antigravityide

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type capturedRequest struct {
	path, query, ua, apiClient, accept, authorization string
	close                                             bool
	proto                                             int
	transfer                                          []string
	body                                              []byte
}

func TestClientSourceRolesHTTP1AndManagementBodies(t *testing.T) {
	requests := make(chan capturedRequest, 8)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- capturedRequest{path: r.URL.Path, query: r.URL.RawQuery, ua: r.UserAgent(), apiClient: r.Header.Get("X-Goog-Api-Client"), accept: r.Header.Get("Accept"), authorization: r.Header.Get("Authorization"), close: r.Close, proto: r.ProtoMajor, transfer: r.TransferEncoding, body: body}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"done":true,"response":{"cloudaicompanionProject":{"id":"fixture-project"}}}`)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client, err := NewClient(ClientOptions{BaseURL: server.URL, HTTPClient: server.Client(), ManagementHTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if client.inference.Transport == client.management.Transport {
		t.Fatal("role pools shared")
	}
	response, err := client.DoInference(context.Background(), "streamGenerateContent", "token", []byte(`{"project":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	inference := <-requests
	if inference.proto != 1 || inference.ua != HubUserAgent || inference.close || inference.query != "alt=sse" || inference.path != "/v1internal:streamGenerateContent" || len(inference.transfer) != 1 || inference.transfer[0] != "chunked" || inference.apiClient != "" || inference.accept != "" {
		t.Fatalf("inference: %+v", inference)
	}
	if inference.authorization != "Bearer token" {
		t.Fatal("missing authorization")
	}
	if _, err := client.LoadCodeAssist(context.Background(), "token"); err != nil {
		t.Fatal(err)
	}
	load := <-requests
	if load.proto != 1 || load.ua != NodeUserAgent || !load.close || load.apiClient != NodeAPIClientHeaderValue || load.accept != "*/*" || load.query != "" {
		t.Fatalf("Node: %+v", load)
	}
	var payload struct {
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(load.body, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Metadata) != 3 || payload.Metadata["ide_type"] != "ANTIGRAVITY" || payload.Metadata["ide_version"] != "2.6.0" || payload.Metadata["ide_name"] != "antigravity" {
		t.Fatalf("metadata: %s", load.body)
	}
	if _, err := client.OnboardUser(context.Background(), "token", "free-tier"); err != nil {
		t.Fatal(err)
	}
	onboard := <-requests
	if !strings.Contains(string(onboard.body), `"tier_id":"free-tier"`) {
		t.Fatalf("onboard: %s", onboard.body)
	}
	if _, err := client.RetrieveUserQuotaSummary(context.Background(), "token", "fixture-project"); err != nil {
		t.Fatal(err)
	}
	quota := <-requests
	if quota.ua != HubUserAgent || quota.close || quota.apiClient != "" || quota.accept != "" || quota.path != "/v1internal:retrieveUserQuotaSummary" {
		t.Fatalf("summary: %+v", quota)
	}
	if _, err := client.SetUserSettings(context.Background(), "token"); err != nil {
		t.Fatal(err)
	}
	privacy := <-requests
	if string(privacy.body) != `{"user_settings":{}}` || privacy.ua != NodeUserAgent {
		t.Fatalf("privacy: %+v", privacy)
	}
}

func TestClientProxyAndCancellation(t *testing.T) {
	var proxied atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "127.0.0.1:1" || r.URL.Path != "/v1internal:loadCodeAssist" || r.UserAgent() != NodeUserAgent {
			t.Errorf("proxy request: %s %s", r.URL, r.UserAgent())
		}
		proxied.Store(true)
		io.WriteString(w, `{}`)
	}))
	defer proxy.Close()
	// The endpoint has no listener: only the configured local proxy can serve it.
	client, err := NewClient(ClientOptions{BaseURL: "http://127.0.0.1:1", ProxyURL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if _, err := client.LoadCodeAssist(context.Background(), "token"); err != nil {
		t.Fatal(err)
	}
	if !proxied.Load() {
		t.Fatal("configured proxy was bypassed")
	}

	started := make(chan struct{})
	cancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {}\n\n")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	defer server.Close()
	streamClient, err := NewClient(ClientOptions{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer streamClient.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := streamClient.DoInference(ctx, "streamGenerateContent", "token", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	_, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancel: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream context not cancelled")
	}
}

func TestInjectedTransportRetainsNetworkGuardAndDeadline(t *testing.T) {
	blocked := errors.New("network guard denied endpoint")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, blocked }
	injected := &http.Client{Transport: transport, Timeout: time.Second}
	client, err := NewClient(ClientOptions{HTTPClient: injected, ManagementHTTPClient: injected})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	_, err = client.LoadCodeAssist(context.Background(), "token")
	if !errors.Is(err, blocked) {
		t.Fatalf("network guard replaced: %v", err)
	}
	if client.management.Timeout != time.Second || client.inference.Timeout != time.Second {
		t.Fatal("injected timeout relaxed")
	}
	if transport.Protocols != nil || !transport.ForceAttemptHTTP2 {
		t.Fatal("injected transport mutated")
	}
}

func TestClientErrorContractAndEndpointAllowlist(t *testing.T) {
	var attempts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"upstream-private-content"}}`)
	}))
	defer server.Close()
	client, err := NewClient(ClientOptions{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	_, err = client.FetchAvailableModels(context.Background(), "token", "project")
	var status *StatusError
	if !errors.As(err, &status) || status.StatusCode != 429 || status.Operation != "fetchAvailableModels" || !strings.Contains(string(status.Body), "upstream-private-content") {
		t.Fatalf("status: %v", err)
	}
	if strings.Contains(err.Error(), "upstream-private-content") || attempts.Load() != 1 {
		t.Fatalf("error disclosure or retry: %v attempts=%d", err, attempts.Load())
	}
	for _, endpoint := range []string{"https://example.com", "https://cloudcode-pa.googleapis.com.evil.invalid", "http://cloudcode-pa.googleapis.com", "https://cloudcode-pa.googleapis.com/path", "https://user:secret@cloudcode-pa.googleapis.com"} {
		if _, err := NewClient(ClientOptions{BaseURL: endpoint}); err == nil {
			t.Fatalf("endpoint accepted: %s", endpoint)
		}
	}
	if _, err := NewAPIRequestWithURL(context.Background(), server.URL, "streamGenerateContent?alt=bad", "token", nil); err == nil {
		t.Fatal("action injection accepted")
	}
}

func TestManagementContextCancellationAndRedirect(t *testing.T) {
	var leaked atomic.Int64
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1); io.WriteString(w, `{}`) }))
	defer sink.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := NewClient(ClientOptions{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	_, err = client.LoadCodeAssist(context.Background(), "private-token")
	var status *StatusError
	if !errors.As(err, &status) || status.StatusCode != 307 || leaked.Load() != 0 {
		t.Fatalf("redirect followed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RetrieveUserQuotaSummary(ctx, "token", "project"); !errors.Is(err, context.Canceled) {
		t.Fatalf("management cancellation: %v", err)
	}
}
