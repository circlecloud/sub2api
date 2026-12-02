package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClientFallsBackFromCodeWhispererToAmazonQOn429AndSetsHeaders(t *testing.T) {
	var seen []struct {
		Target        string
		Authorization string
		UserAgent     string
		AmzUserAgent  string
		AgentMode     string
		Origin        string
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var payload KiroPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		seen = append(seen, struct {
			Target        string
			Authorization string
			UserAgent     string
			AmzUserAgent  string
			AgentMode     string
			Origin        string
		}{
			Target:        r.Header.Get("X-Amz-Target"),
			Authorization: r.Header.Get("Authorization"),
			UserAgent:     r.Header.Get("User-Agent"),
			AmzUserAgent:  r.Header.Get("X-Amz-User-Agent"),
			AgentMode:     r.Header.Get("x-amzn-kiro-agent-mode"),
			Origin:        payload.ConversationState.CurrentMessage.UserInputMessage.Origin,
		})

		if len(seen) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	client := NewClient(ClientOptions{
		HTTPClient: server.Client(),
		Endpoints: []Endpoint{
			{Name: "CodeWhisperer", URL: server.URL, Origin: "AI_EDITOR", AmzTarget: "AmazonCodeWhispererStreamingService.GenerateAssistantResponse"},
			{Name: "AmazonQ", URL: server.URL, Origin: "CLI", AmzTarget: "AmazonQDeveloperStreamingService.SendMessage"},
		},
		UserAgent:    "test-user-agent",
		AmzUserAgent: "test-amz-user-agent",
		AgentMode:    "spec",
	})

	payload := &KiroPayload{}
	payload.ConversationState.CurrentMessage.UserInputMessage.Content = "hello"
	resp, err := client.Do(context.Background(), "access-token", payload)
	if err != nil {
		t.Fatalf("Do returned error: %v", err)
	}
	defer resp.Response.Body.Close()
	body, _ := io.ReadAll(resp.Response.Body)
	if string(body) != "ok" {
		t.Fatalf("response body = %q", string(body))
	}
	if resp.Endpoint.Name != "AmazonQ" {
		t.Fatalf("endpoint = %q, want AmazonQ", resp.Endpoint.Name)
	}
	if len(seen) != 2 {
		t.Fatalf("request count = %d, want 2", len(seen))
	}
	if seen[0].Target != "AmazonCodeWhispererStreamingService.GenerateAssistantResponse" || seen[0].Origin != "AI_EDITOR" {
		t.Fatalf("unexpected first request: %+v", seen[0])
	}
	if seen[1].Target != "AmazonQDeveloperStreamingService.SendMessage" || seen[1].Origin != "CLI" {
		t.Fatalf("unexpected second request: %+v", seen[1])
	}
	for i, req := range seen {
		if req.Authorization != "Bearer access-token" {
			t.Fatalf("request %d Authorization = %q", i, req.Authorization)
		}
		if req.UserAgent != "test-user-agent" || req.AmzUserAgent != "test-amz-user-agent" || req.AgentMode != "spec" {
			t.Fatalf("request %d missing expected headers: %+v", i, req)
		}
	}
}

func TestClientFinalFailurePreservesLastErrorChain(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	client := NewClient(ClientOptions{
		HTTPClient: server.Client(),
		Endpoints: []Endpoint{
			{Name: "CodeWhisperer", URL: server.URL, Origin: "AI_EDITOR", AmzTarget: "AmazonCodeWhispererStreamingService.GenerateAssistantResponse"},
			{Name: "AmazonQ", URL: server.URL, Origin: "CLI", AmzTarget: "AmazonQDeveloperStreamingService.SendMessage"},
		},
	})

	payload := &KiroPayload{}
	_, err := client.Do(context.Background(), "access-token", payload)
	if err == nil {
		t.Fatalf("Do returned nil error, want final failure")
	}
	if !errors.Is(err, ErrAllEndpointsFailed) {
		t.Fatalf("Do error = %v, want ErrAllEndpointsFailed in chain", err)
	}
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("Do error = %v, want HTTPStatusError in chain", err)
	}
	if statusErr.Endpoint != "AmazonQ" || statusErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("HTTPStatusError = %+v, want AmazonQ 429", statusErr)
	}
}

func TestDefaultKiroEndpointUsesKiroRsIdePath(t *testing.T) {
	endpoint := DefaultIDEEndpoint(RequestOptions{APIRegion: "eu-west-1"})

	if endpoint.Name != "IDE" {
		t.Fatalf("endpoint name = %q, want IDE", endpoint.Name)
	}
	if endpoint.URL != "https://q.eu-west-1.amazonaws.com/generateAssistantResponse" {
		t.Fatalf("endpoint URL = %q, want kiro.rs IDE q endpoint", endpoint.URL)
	}
	if endpoint.Origin != "AI_EDITOR" {
		t.Fatalf("endpoint origin = %q, want AI_EDITOR", endpoint.Origin)
	}
}

func TestClientDoWithOptionsUsesCredentialEndpointWhenRegistered(t *testing.T) {
	var hit string
	serverIDE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = "ide"
		w.WriteHeader(http.StatusOK)
	}))
	defer serverIDE.Close()
	serverCustom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = "custom"
		w.WriteHeader(http.StatusOK)
	}))
	defer serverCustom.Close()

	client := NewClient(ClientOptions{
		HTTPClient: serverIDE.Client(),
		Endpoints: []Endpoint{
			{Name: "ide", URL: serverIDE.URL, Origin: "AI_EDITOR"},
			{Name: "custom", URL: serverCustom.URL, Origin: "AI_EDITOR"},
		},
	})
	payload := &KiroPayload{}

	resp, err := client.DoWithOptions(context.Background(), "access-token", payload, RequestOptions{Endpoint: "custom"})
	require.NoError(t, err)
	defer resp.Response.Body.Close()
	require.Equal(t, "custom", hit)
	require.Equal(t, "custom", resp.Endpoint.Name)
}

func TestClientDoWithOptionsUnknownEndpointFallsBackToIDE(t *testing.T) {
	var hit string
	serverIDE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = "ide"
		w.WriteHeader(http.StatusOK)
	}))
	defer serverIDE.Close()
	serverCustom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = "custom"
		w.WriteHeader(http.StatusOK)
	}))
	defer serverCustom.Close()

	client := NewClient(ClientOptions{
		HTTPClient: serverIDE.Client(),
		Endpoints: []Endpoint{
			{Name: "ide", URL: serverIDE.URL, Origin: "AI_EDITOR"},
			{Name: "custom", URL: serverCustom.URL, Origin: "AI_EDITOR"},
		},
	})
	payload := &KiroPayload{}

	resp, err := client.DoWithOptions(context.Background(), "access-token", payload, RequestOptions{Endpoint: "missing"})
	require.NoError(t, err)
	defer resp.Response.Body.Close()
	require.Equal(t, "ide", hit)
	require.Equal(t, "ide", resp.Endpoint.Name)
}

func TestClientDoWithOptionsMatchesKiroRsIdeHeadersAndPayload(t *testing.T) {
	var seen struct {
		Host          string
		Authorization string
		UserAgent     string
		AmzUserAgent  string
		AgentMode     string
		OptOut        string
		SDKRequest    string
		InvocationID  string
		TokenType     string
		HasTarget     bool
		Origin        string
		ProfileARN    string
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var payload KiroPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		_, hasTarget := r.Header["X-Amz-Target"]
		seen = struct {
			Host          string
			Authorization string
			UserAgent     string
			AmzUserAgent  string
			AgentMode     string
			OptOut        string
			SDKRequest    string
			InvocationID  string
			TokenType     string
			HasTarget     bool
			Origin        string
			ProfileARN    string
		}{
			Host:          r.Host,
			Authorization: r.Header.Get("Authorization"),
			UserAgent:     r.Header.Get("User-Agent"),
			AmzUserAgent:  r.Header.Get("X-Amz-User-Agent"),
			AgentMode:     r.Header.Get("x-amzn-kiro-agent-mode"),
			OptOut:        r.Header.Get("x-amzn-codewhisperer-optout"),
			SDKRequest:    r.Header.Get("Amz-Sdk-Request"),
			InvocationID:  r.Header.Get("Amz-Sdk-Invocation-Id"),
			TokenType:     r.Header.Get("tokentype"),
			HasTarget:     hasTarget,
			Origin:        payload.ConversationState.CurrentMessage.UserInputMessage.Origin,
			ProfileARN:    payload.ProfileArn,
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	client := NewClient(ClientOptions{
		HTTPClient: server.Client(),
		Endpoints:  []Endpoint{{Name: "IDE", URL: server.URL, Origin: "AI_EDITOR"}},
	})
	payload := &KiroPayload{}
	payload.ConversationState.CurrentMessage.UserInputMessage.Content = "hello"

	resp, err := client.DoWithOptions(context.Background(), "access-token", payload, RequestOptions{
		APIRegion:     "us-west-2",
		MachineID:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		KiroVersion:   "0.11.107",
		SystemVersion: "darwin#24.6.0",
		NodeVersion:   "22.22.0",
		ProfileARN:    "arn:aws:codewhisperer:us-west-2:123456789012:profile/test",
		IsAPIKey:      true,
	})
	if err != nil {
		t.Fatalf("DoWithOptions returned error: %v", err)
	}
	defer resp.Response.Body.Close()

	if seen.Host != "q.us-west-2.amazonaws.com" {
		t.Fatalf("Host = %q, want q.us-west-2.amazonaws.com", seen.Host)
	}
	if seen.Authorization != "Bearer access-token" {
		t.Fatalf("Authorization = %q", seen.Authorization)
	}
	wantUA := "aws-sdk-js/1.0.34 ua/2.1 os/darwin#24.6.0 lang/js md/nodejs#22.22.0 api/codewhispererstreaming#1.0.34 m/E KiroIDE-0.11.107-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if seen.UserAgent != wantUA {
		t.Fatalf("User-Agent = %q, want %q", seen.UserAgent, wantUA)
	}
	wantAmzUA := "aws-sdk-js/1.0.34 KiroIDE-0.11.107-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if seen.AmzUserAgent != wantAmzUA {
		t.Fatalf("X-Amz-User-Agent = %q, want %q", seen.AmzUserAgent, wantAmzUA)
	}
	if seen.AgentMode != "vibe" || seen.OptOut != "true" || seen.SDKRequest != "attempt=1; max=3" {
		t.Fatalf("missing kiro.rs headers: %+v", seen)
	}
	if seen.InvocationID == "" {
		t.Fatalf("missing Amz-Sdk-Invocation-Id")
	}
	if seen.TokenType != "API_KEY" {
		t.Fatalf("tokentype = %q, want API_KEY", seen.TokenType)
	}
	if seen.HasTarget {
		t.Fatalf("X-Amz-Target should not be set for kiro.rs IDE endpoint")
	}
	if seen.Origin != "AI_EDITOR" {
		t.Fatalf("origin = %q, want AI_EDITOR", seen.Origin)
	}
	if seen.ProfileARN != "arn:aws:codewhisperer:us-west-2:123456789012:profile/test" {
		t.Fatalf("profileArn = %q", seen.ProfileARN)
	}
}

func TestHTTPStatusError(t *testing.T) {
	err := &HTTPStatusError{Endpoint: "CodeWhisperer", StatusCode: 403, Body: "forbidden"}
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("403 should match ErrUnauthorized")
	}
	if err.Error() == "" {
		t.Fatalf("empty error string")
	}
}

func TestClientRateLimitedBodyAndEndpointSummaries(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantBody string
	}{
		{name: "with body", body: `{"message":"daily quota reached"}`, wantBody: `{"message":"daily quota reached"}`},
		{name: "empty body", body: "", wantBody: "rate limited"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer r.Body.Close()
				calls++
				if calls == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte("unavailable"))
					return
				}
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			client := NewClient(ClientOptions{
				HTTPClient: server.Client(),
				Endpoints: []Endpoint{
					{Name: "CodeWhisperer", URL: server.URL, Origin: "AI_EDITOR"},
					{Name: "AmazonQ", URL: server.URL, Origin: "CLI"},
				},
			})
			_, err := client.Do(context.Background(), "access-token", &KiroPayload{})
			require.Error(t, err)
			require.ErrorIs(t, err, ErrAllEndpointsFailed)
			var statusErr *HTTPStatusError
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, "AmazonQ", statusErr.Endpoint)
			require.Equal(t, http.StatusTooManyRequests, statusErr.StatusCode)
			require.Equal(t, tt.wantBody, statusErr.Body)
			require.Contains(t, err.Error(), "earlier attempts: CodeWhisperer HTTP 503")
		})
	}
}

func TestNewClientDefaultHTTPClientBoundsOnlyResponseHeaders(t *testing.T) {
	httpClient := NewClient(ClientOptions{}).httpClient
	require.Zero(t, httpClient.Timeout)
	transport, ok := httpClient.Transport.(*http.Transport)
	require.True(t, ok)
	require.Equal(t, 300*time.Second, transport.ResponseHeaderTimeout)
}
