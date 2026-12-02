package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imroc/req/v3"
)

func TestOpenAIWebBootstrapParseScriptsDataBuildAndHash(t *testing.T) {
	html := `<html data-build="html-build"><head><script src="/_next/static/chunks/c/abc123/_build.js"></script><script src='/relative.js'></script><script src="https://cdn.example.com/app.js"></script></head></html>`
	info := ParseOpenAIWebBootstrapInfo(html)
	if len(info.ScriptSources) != 3 {
		t.Fatalf("ScriptSources len = %d: %#v", len(info.ScriptSources), info.ScriptSources)
	}
	if info.ScriptSources[0] != "https://chatgpt.com/_next/static/chunks/c/abc123/_build.js" {
		t.Fatalf("relative script not normalized: %#v", info.ScriptSources)
	}
	if info.ScriptSources[1] != "https://chatgpt.com/relative.js" || info.ScriptSources[2] != "https://cdn.example.com/app.js" {
		t.Fatalf("unexpected scripts: %#v", info.ScriptSources)
	}
	if info.DataBuild != "html-build" {
		t.Fatalf("DataBuild = %q", info.DataBuild)
	}
	sum := sha256.Sum256([]byte(html))
	if info.HTMLHash != hex.EncodeToString(sum[:])[:16] {
		t.Fatalf("HTMLHash = %q", info.HTMLHash)
	}
	if info.FetchedAt.IsZero() {
		t.Fatalf("FetchedAt is zero")
	}
}

func TestOpenAIWebBootstrapParseFallbacks(t *testing.T) {
	info := ParseOpenAIWebBootstrapInfo(`<html><script src="/assets/c/build-id/_chunk.js"></script></html>`)
	if info.DataBuild != "c/build-id/_" {
		t.Fatalf("DataBuild = %q", info.DataBuild)
	}

	empty := ParseOpenAIWebBootstrapInfo("")
	if len(empty.ScriptSources) != 1 || empty.ScriptSources[0] != defaultOpenAIWebSentinelScript {
		t.Fatalf("fallback scripts = %#v", empty.ScriptSources)
	}
	if empty.HTMLHash == "" {
		t.Fatalf("empty html should still have hash")
	}
}

func TestOpenAIWebBootstrapCacheTTL(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)

	ua := "Mozilla/5.0 test"
	cacheOpenAIWebBootstrapInfo(ua, OpenAIWebBootstrapInfo{
		ScriptSources: []string{"https://chatgpt.com/assets/c/cache/_chunk.js"},
		DataBuild:     "cache-build",
		FetchedAt:     time.Now(),
	})
	cached, ok := cachedOpenAIWebBootstrapInfo(ua)
	if !ok || cached.DataBuild != "cache-build" || len(cached.ScriptSources) != 1 {
		t.Fatalf("cached info = %#v ok=%v", cached, ok)
	}
	cached.ScriptSources[0] = "mutated"
	cachedAgain, _ := cachedOpenAIWebBootstrapInfo(ua)
	if cachedAgain.ScriptSources[0] == "mutated" {
		t.Fatalf("cached info was not cloned")
	}
	cacheOpenAIWebBootstrapInfo(ua, OpenAIWebBootstrapInfo{FetchedAt: time.Now().Add(-openAIWebBootstrapCacheTTL - time.Second)})
	if _, ok := cachedOpenAIWebBootstrapInfo(ua); ok {
		t.Fatalf("expired bootstrap cache should miss")
	}
}

func TestOpenAIWebBootstrapRecentFailureReturnsTrueUntilTTL(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)

	ua := "Mozilla/5.0 BootstrapRecentFailureTest"
	markOpenAIWebBootstrapFailure(ua)
	if !recentOpenAIWebBootstrapFailure(ua) {
		t.Fatalf("recent bootstrap failure should be visible to callers")
	}

	openAIWebBootstrapCacheMu.Lock()
	openAIWebBootstrapFailureCache[openAIWebBootstrapCacheKey(ua)] = time.Now().Add(-openAIWebBootstrapFailureTTL - time.Second)
	openAIWebBootstrapCacheMu.Unlock()
	if recentOpenAIWebBootstrapFailure(ua) {
		t.Fatalf("expired bootstrap failure should not be recent")
	}
	if openAIWebBootstrapFailureRecordedForTest(ua) {
		t.Fatalf("expired bootstrap failure should be pruned")
	}
}

func TestBootstrapOpenAIWebBackendAPICachesSuccessfulBootstrapAndReturnsNilOnCacheHit(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)
	var bootstrapCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if calls := bootstrapCalls.Add(1); calls != 1 {
			t.Fatalf("unexpected bootstrap cache miss on call %d", calls)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html data-build="cache-hit-build"><head><script src="/_next/static/chunks/c/cache-hit-build/_chunk.js"></script></head></html>`))
	}))
	defer server.Close()
	defer overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")()

	ua := "Mozilla/5.0 BootstrapCacheHitTest"
	headers := http.Header{}
	headers.Set("User-Agent", ua)

	if err := bootstrapOpenAIWebBackendAPI(context.Background(), req.C(), headers); err != nil {
		t.Fatalf("first bootstrap error = %v", err)
	}
	if err := bootstrapOpenAIWebBackendAPI(context.Background(), req.C(), headers); err != nil {
		t.Fatalf("cached bootstrap error = %v", err)
	}
	if calls := bootstrapCalls.Load(); calls != 1 {
		t.Fatalf("bootstrap calls = %d, want 1", calls)
	}
}

func TestBootstrapOpenAIWebBackendAPIReturnsErrorOnInvalidBootstrap(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)
	var bootstrapCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		bootstrapCalls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head></head><body>missing build metadata</body></html>`))
	}))
	defer server.Close()
	defer overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")()

	ua := "Mozilla/5.0 BootstrapInvalidTest"
	headers := http.Header{}
	headers.Set("User-Agent", ua)

	err := bootstrapOpenAIWebBackendAPI(context.Background(), req.C(), headers)

	if err == nil {
		t.Fatal("expected invalid bootstrap to return an error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "bootstrap") {
		t.Fatalf("bootstrap error = %q, want it to mention bootstrap", err.Error())
	}
	if !openAIWebBootstrapFailureRecordedForTest(ua) {
		t.Fatalf("invalid bootstrap should still record a diagnostic failure")
	}

	err = bootstrapOpenAIWebBackendAPI(context.Background(), req.C(), headers)
	if err != nil {
		t.Fatalf("recent bootstrap failure should be treated as a temporary cache hit, got %v", err)
	}
	if calls := bootstrapCalls.Load(); calls != 1 {
		t.Fatalf("web backend bootstrap calls = %d, want no retry during failure TTL", calls)
	}
}

func TestBootstrapOpenAIWebBackendAPIPrefixesNonSuccessStatusErrorWithBootstrap(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"detail":"upstream overloaded"}`))
	}))
	defer server.Close()
	defer overrideOpenAIWebBackendURLForTest(&openAIWebBackendStartURL, server.URL+"/")()

	ua := "Mozilla/5.0 BootstrapStatusFailureTest"
	headers := http.Header{}
	headers.Set("User-Agent", ua)

	err := bootstrapOpenAIWebBackendAPI(context.Background(), req.C(), headers)

	if err == nil {
		t.Fatal("expected non-success bootstrap to return an error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "bootstrap") {
		t.Fatalf("bootstrap error = %q, want it to mention bootstrap", err.Error())
	}
	if !strings.Contains(err.Error(), "upstream overloaded") {
		t.Fatalf("bootstrap error = %q, want it to retain upstream message", err.Error())
	}
	var statusErr *openAIImageStatusError
	if !errors.As(err, &statusErr) || statusErr == nil {
		t.Fatalf("bootstrap error = %T, want openAIImageStatusError", err)
	}
	if statusErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status code = %d, want %d", statusErr.StatusCode, http.StatusServiceUnavailable)
	}
}

func TestBootstrapOpenAIWebBackendAPIClosesBodyOnNonSuccessStatus(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)

	const body = `{"detail":"close marker"}`
	var closes atomic.Int32
	client := req.C()
	client.GetTransport().WrapRoundTripFunc(func(rt http.RoundTripper) req.HttpRoundTripFunc {
		return func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Status:     "503 Service Unavailable",
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       &closeTrackingBody{reader: strings.NewReader(body), closes: &closes},
				Request:    req,
			}, nil
		}
	})

	ua := "Mozilla/5.0 BootstrapCloseBodyStatusFailureTest"
	headers := http.Header{}
	headers.Set("User-Agent", ua)

	err := bootstrapOpenAIWebBackendAPI(context.Background(), client, headers)

	if err == nil {
		t.Fatal("expected non-success bootstrap to return an error")
	}
	if got := closes.Load(); got != 1 {
		t.Fatalf("body close count = %d, want 1", got)
	}
	if !strings.Contains(err.Error(), "close marker") {
		t.Fatalf("bootstrap error = %q, want it to retain upstream message", err.Error())
	}
	var statusErr *openAIImageStatusError
	if !errors.As(err, &statusErr) || statusErr == nil {
		t.Fatalf("bootstrap error = %T, want openAIImageStatusError", err)
	}
	if string(statusErr.ResponseBody) != body {
		t.Fatalf("status error body = %q, want %q", string(statusErr.ResponseBody), body)
	}
}

func TestBootstrapOpenAIWebBackendAPIReturnsBootstrapErrorOnRequestFailure(t *testing.T) {
	resetOpenAIWebBootstrapCachesForTest(t)

	upstreamErr := errors.New("request failed for transport test")
	var roundTrips atomic.Int32
	client := req.C()
	client.GetTransport().WrapRoundTripFunc(func(rt http.RoundTripper) req.HttpRoundTripFunc {
		return func(req *http.Request) (*http.Response, error) {
			roundTrips.Add(1)
			return nil, upstreamErr
		}
	})

	ua := "Mozilla/5.0 BootstrapRequestFailureTest"
	headers := http.Header{}
	headers.Set("User-Agent", ua)

	err := bootstrapOpenAIWebBackendAPI(context.Background(), client, headers)

	if err == nil {
		t.Fatal("expected request failure to return an error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "bootstrap") {
		t.Fatalf("bootstrap error = %q, want it to mention bootstrap", err.Error())
	}
	if !errors.Is(err, upstreamErr) {
		t.Fatalf("bootstrap error = %v, want it to wrap request error", err)
	}
	if !openAIWebBootstrapFailureRecordedForTest(ua) {
		t.Fatalf("request failure should still record a diagnostic bootstrap failure")
	}

	err = bootstrapOpenAIWebBackendAPI(context.Background(), client, headers)
	if err != nil {
		t.Fatalf("recent bootstrap failure should be treated as a temporary cache hit, got %v", err)
	}
	if calls := roundTrips.Load(); calls != 1 {
		t.Fatalf("web backend bootstrap round trips = %d, want no retry during failure TTL", calls)
	}
}

func openAIWebBootstrapFailureRecordedForTest(userAgent string) bool {
	openAIWebBootstrapCacheMu.Lock()
	_, ok := openAIWebBootstrapFailureCache[openAIWebBootstrapCacheKey(userAgent)]
	openAIWebBootstrapCacheMu.Unlock()
	return ok
}

func resetOpenAIWebBootstrapCachesForTest(t *testing.T) {
	t.Helper()
	openAIWebBootstrapCacheMu.Lock()
	oldCache := openAIWebBootstrapCache
	oldFailureCache := openAIWebBootstrapFailureCache
	openAIWebBootstrapCache = map[string]OpenAIWebBootstrapInfo{}
	openAIWebBootstrapFailureCache = map[string]time.Time{}
	openAIWebBootstrapCacheMu.Unlock()
	t.Cleanup(func() {
		openAIWebBootstrapCacheMu.Lock()
		openAIWebBootstrapCache = oldCache
		openAIWebBootstrapFailureCache = oldFailureCache
		openAIWebBootstrapCacheMu.Unlock()
	})
}

type closeTrackingBody struct {
	reader io.Reader
	closes *atomic.Int32
}

func (b *closeTrackingBody) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}

func (b *closeTrackingBody) Close() error {
	b.closes.Add(1)
	return nil
}
