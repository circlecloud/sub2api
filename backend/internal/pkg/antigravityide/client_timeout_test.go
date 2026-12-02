package antigravityide

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInferenceRoleTimeoutDefaultsAndExplicitDeadlines(t *testing.T) {
	client, err := NewClient(ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if client.inference.Timeout != 0 || client.inference.Transport.(*http.Transport).ResponseHeaderTimeout != 120*time.Second {
		t.Fatal("SSE timeout does not match source")
	}
	if client.finite.Timeout != 10*time.Minute || client.finite.Transport.(*http.Transport).ResponseHeaderTimeout != 0 {
		t.Fatal("finite inference timeout does not match source")
	}
	if client.management.Timeout != 30*time.Second || client.management.Transport.(*http.Transport).ResponseHeaderTimeout != 30*time.Second {
		t.Fatal("management deadline changed")
	}
	injected := &http.Client{Timeout: 7 * time.Minute, Transport: &http.Transport{ResponseHeaderTimeout: 17 * time.Second}}
	explicit, err := NewClient(ClientOptions{HTTPClient: injected, ManagementHTTPClient: injected})
	if err != nil {
		t.Fatal(err)
	}
	defer explicit.CloseIdleConnections()
	for _, role := range []*http.Client{explicit.inference, explicit.finite, explicit.management} {
		if role.Timeout != 7*time.Minute || role.Transport.(*http.Transport).ResponseHeaderTimeout != 17*time.Second {
			t.Fatal("injected explicit deadline overwritten")
		}
	}
}

func TestFiniteJSONCanWaitBeyondSSEHeaderDeadline(t *testing.T) {
	const streamHeaderDeadline = 15 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(4 * streamHeaderDeadline):
		case <-r.Context().Done():
			return
		}
		if strings.HasSuffix(r.URL.Path, ":generateContent") {
			io.WriteString(w, `{"response":{"candidates":[{"finishReason":"STOP"}]}}`)
			return
		}
		io.WriteString(w, "data: {}\n\n")
	}))
	defer server.Close()
	client, err := NewClient(ClientOptions{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	client.inference.Transport.(*http.Transport).ResponseHeaderTimeout = streamHeaderDeadline
	client.finite.Timeout = time.Second
	if resp, err := client.DoInference(context.Background(), "streamGenerateContent", "token", []byte(`{}`)); err == nil {
		resp.Body.Close()
		t.Fatal("SSE header bound not applied")
	}
	response, err := client.DoInference(context.Background(), "generateContent", "token", []byte(`{}`))
	if err != nil {
		t.Fatalf("slow finite JSON rejected: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if !strings.Contains(string(body), "finishReason") {
		t.Fatalf("finite response: %s", body)
	}
}
