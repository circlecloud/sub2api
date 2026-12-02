package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
)

func TestKiroModelFetcherListAvailableModelsSetsAmazonQHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("Content-Type"); got != "application/x-amz-json-1.0" {
			t.Fatalf("Content-Type = %q", got)
		}
		if got := r.Header.Get("X-Amz-Target"); got != "AmazonCodeWhispererService.ListAvailableModels" {
			t.Fatalf("X-Amz-Target = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "AmazonQ-For-CLI/Version/test-version" {
			t.Fatalf("User-Agent = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
			t.Fatalf("Authorization = %q", got)
		}
		if got := r.URL.Query().Get("origin"); got != "AI_EDITOR" {
			t.Fatalf("origin query = %q", got)
		}
		if got := r.URL.Query().Get("maxResults"); got != "100" {
			t.Fatalf("maxResults query = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["origin"] != "AI_EDITOR" || body["maxResults"].(float64) != 100 {
			t.Fatalf("unexpected body: %+v", body)
		}
		_, _ = w.Write([]byte(`{"models":[{"model_id":"claude-sonnet-4.6"}]}`))
	}))
	defer server.Close()

	fetcher := &defaultKiroModelFetcher{httpClient: server.Client(), baseURL: server.URL}
	models, err := fetcher.FetchAvailableModels(context.Background(), "access-token", kiro.RequestOptions{APIRegion: "us-west-2", KiroVersion: "test-version"})
	if err != nil {
		t.Fatalf("FetchAvailableModels returned error: %v", err)
	}
	if len(models) != 1 || models[0].ID != "claude-sonnet-4.6" {
		t.Fatalf("models = %+v", models)
	}
}

func TestKiroModelFetcherListAvailableModelsIncludesProfileArn(t *testing.T) {
	const profileARN = "arn:aws:codewhisperer:us-west-2:123456789012:profile/test"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("profileArn"); got != profileARN {
			t.Fatalf("profileArn query = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["profileArn"] != profileARN {
			t.Fatalf("profileArn body = %q", body["profileArn"])
		}
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer server.Close()

	fetcher := &defaultKiroModelFetcher{httpClient: server.Client(), baseURL: server.URL}
	_, err := fetcher.FetchAvailableModels(context.Background(), "access-token", kiro.RequestOptions{APIRegion: "us-west-2", ProfileARN: profileARN})
	if err != nil {
		t.Fatalf("FetchAvailableModels returned error: %v", err)
	}
}

func TestKiroModelFetcherListAvailableModelsPaginates(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch requests {
		case 1:
			if got := r.URL.Query().Get("nextToken"); got != "" {
				t.Fatalf("first nextToken query = %q", got)
			}
			_, _ = w.Write([]byte(`{"models":[{"model_id":"page-one"}],"nextToken":"page-2"}`))
		case 2:
			if got := r.URL.Query().Get("nextToken"); got != "page-2" {
				t.Fatalf("second nextToken query = %q", got)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body["nextToken"] != "page-2" {
				t.Fatalf("second nextToken body = %q", body["nextToken"])
			}
			_, _ = w.Write([]byte(`{"models":[{"model_id":"page-two"}]}`))
		default:
			t.Fatalf("unexpected request %d", requests)
		}
	}))
	defer server.Close()

	fetcher := &defaultKiroModelFetcher{httpClient: server.Client(), baseURL: server.URL}
	models, err := fetcher.FetchAvailableModels(context.Background(), "access-token", kiro.RequestOptions{APIRegion: "us-west-2"})
	if err != nil {
		t.Fatalf("FetchAvailableModels returned error: %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
	if len(models) != 2 || models[0].ID != "page-one" || models[1].ID != "page-two" {
		t.Fatalf("models = %+v", models)
	}
}

func TestKiroModelFetcherListAvailableModelsAddsAPIKeyTokenType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("tokentype"); got != "API_KEY" {
			t.Fatalf("tokentype = %q", got)
		}
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer server.Close()

	fetcher := &defaultKiroModelFetcher{httpClient: server.Client(), baseURL: server.URL}
	_, err := fetcher.FetchAvailableModels(context.Background(), "api-key", kiro.RequestOptions{APIRegion: "us-west-2", IsAPIKey: true})
	if err != nil {
		t.Fatalf("FetchAvailableModels returned error: %v", err)
	}
}

func TestKiroModelFetcherListAvailableModelsUsesResolvedProxy(t *testing.T) {
	proxyCalled := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalled = true
		hostHeader, err := url.Parse("//" + r.Host)
		if err != nil {
			t.Fatalf("parse proxy target Host header %q: %v", r.Host, err)
		}
		if got := hostHeader.Hostname(); got != "q.us-west-2.amazonaws.com" {
			t.Fatalf("proxy target Host header hostname = %q", got)
		}
		if got := r.URL.Scheme; got != "http" {
			t.Fatalf("proxy request URL scheme = %q", got)
		}
		_, _ = w.Write([]byte(`{"models":[{"model_id":"proxied-model"}]}`))
	}))
	defer proxy.Close()

	fetcher := &defaultKiroModelFetcher{baseURL: "http://models.example"}
	models, err := fetcher.FetchAvailableModelsWithProxy(context.Background(), "access-token", kiro.RequestOptions{APIRegion: "us-west-2"}, proxy.URL)
	if err != nil {
		t.Fatalf("FetchAvailableModelsWithProxy returned error: %v", err)
	}
	if !proxyCalled {
		t.Fatal("proxy was not called")
	}
	if len(models) != 1 || models[0].ID != "proxied-model" {
		t.Fatalf("models = %+v", models)
	}
}

func TestKiroModelFetcherListAvailableModelsReturnsHTTPErrorBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusInternalServerError)
	}))
	defer server.Close()

	fetcher := &defaultKiroModelFetcher{httpClient: server.Client(), baseURL: server.URL}
	_, err := fetcher.FetchAvailableModels(context.Background(), "access-token", kiro.RequestOptions{APIRegion: "us-west-2"})
	if err == nil {
		t.Fatalf("FetchAvailableModels returned nil error, want HTTP error")
	}
	if !strings.Contains(err.Error(), "http 500") || !strings.Contains(err.Error(), "upstream unavailable") {
		t.Fatalf("FetchAvailableModels error = %v", err)
	}
}
