//go:build unit

package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type seedreamTimingLocalUpstream struct {
	httpUpstreamRecorder
	client *http.Client
	target *url.URL
	reused []bool
}

func (u *seedreamTimingLocalUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	req = req.Clone(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { u.reused = append(u.reused, info.Reused) }}))
	req.URL.Scheme, req.URL.Host = u.target.Scheme, u.target.Host
	return u.client.Do(req)
}

func TestSeedreamAttemptTimingTLSForwardPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, legacy := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("legacy=%t/stream=%t", legacy, stream), func(t *testing.T) {
				encoded := encodeOpenAIImageTestWebPVP8X(1536, 1024)
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
					} else {
						w.Header().Set("Content-Type", "application/json")
					}
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					time.Sleep(20 * time.Millisecond)
					if stream {
						_, _ = io.WriteString(w, ": upstream keepalive\n\n")
					} else {
						_, _ = io.WriteString(w, " ")
					}
					w.(http.Flusher).Flush()
					time.Sleep(20 * time.Millisecond)
					if stream {
						_, _ = fmt.Fprintf(w, "data: {\"type\":\"image_generation.completed\",\"b64_json\":%q,\"usage\":{\"input_tokens\":7,\"output_tokens\":11}}\n\n", encoded)
					} else {
						_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}],"usage":{"input_tokens":7,"output_tokens":11}}`, encoded)
					}
				}))
				defer server.Close()
				target, err := url.Parse(server.URL)
				require.NoError(t, err)
				upstream := &seedreamTimingLocalUpstream{client: server.Client(), target: target}
				svc := &OpenAIGatewayService{httpUpstream: upstream}
				for attempt := 0; attempt < 2; attempt++ {
					account := seedreamTestAccount()
					account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "doubao-seedream-4-0"}
					task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw","stream":%t}`, stream))
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
					var result *OpenAIForwardResult
					if legacy {
						result, err = svc.forwardOpenAIImagesAPIKey(context.Background(), c, account, task.Body, task.ToImagesRequest(), "")
					} else {
						var image *OpenAIImageResult
						image, err = svc.ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
						if image != nil {
							result = openAIImageResultToForwardResult(task, image)
						}
					}
					require.NoError(t, err)
					require.NotNil(t, result)
					require.NotNil(t, result.FirstByteMs)
					require.NotNil(t, result.FirstTokenMs)
					require.Nil(t, result.StreamFirstEventMs)
					require.Equal(t, *result.FirstByteMs, *result.FirstTokenMs)
					// Both delayed body reads affect Duration, not TLS-ready latency.
					require.GreaterOrEqual(t, result.Duration.Milliseconds()-int64(*result.FirstTokenMs), int64(35))
					require.Equal(t, 1, result.ImageCount)
					require.Equal(t, 7, result.Usage.InputTokens)
					require.Equal(t, 11, result.Usage.OutputTokens)

					usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
					billing := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
					require.NoError(t, billing.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
						Result: result, APIKey: &APIKey{ID: 10}, User: &User{ID: 20}, Account: account,
					}))
					require.NotNil(t, usageRepo.lastLog)
					require.Equal(t, result.FirstByteMs, usageRepo.lastLog.FirstByteMs)
					require.Equal(t, result.FirstTokenMs, usageRepo.lastLog.FirstTokenMs)
					require.Equal(t, usageRepo.lastLog.FirstByteMs, usageRepo.lastLog.FirstTokenMs)
					require.Nil(t, usageRepo.lastLog.StreamFirstEventMs)
					require.Equal(t, result.ImageCount, usageRepo.lastLog.ImageCount)
					require.Equal(t, result.Model, usageRepo.lastLog.Model)
					require.Equal(t, result.Usage.OutputTokens, usageRepo.lastLog.OutputTokens)
				}
				require.Equal(t, []bool{false, true}, upstream.reused)
			})
		}
	}
}

func TestSeedreamAttemptTimingBodyIsolation(t *testing.T) {
	start := time.Now()
	for _, ready := range []bool{false, true} {
		t.Run(fmt.Sprintf("ready=%t", ready), func(t *testing.T) {
			timing := &seedreamAttemptTiming{start: start}
			if ready {
				timing.ready = start.Add(25 * time.Millisecond)
			}
			previous := 500
			duration := 20 * time.Second
			image := &OpenAIImageResult{FirstByteMs: &previous, FirstTokenMs: &previous, StreamFirstEventMs: &previous, Duration: duration}
			forward := &OpenAIForwardResult{FirstByteMs: &previous, FirstTokenMs: &previous, StreamFirstEventMs: &previous, Duration: duration}
			timing.applyImageTiming(image)
			timing.applyOpenAITiming(forward)
			if ready {
				require.Equal(t, 25, *image.FirstByteMs)
				require.Equal(t, 25, *forward.FirstByteMs)
			} else {
				require.Nil(t, image.FirstByteMs)
				require.Nil(t, forward.FirstByteMs)
			}
			require.Equal(t, image.FirstByteMs, image.FirstTokenMs)
			require.Equal(t, forward.FirstByteMs, forward.FirstTokenMs)
			require.Nil(t, image.StreamFirstEventMs)
			require.Nil(t, forward.StreamFirstEventMs)
			require.Equal(t, duration, image.Duration)
			require.Equal(t, duration, forward.Duration)
		})
	}
}

func TestSeedreamAttemptTimingMissingTraceAndProviderIsolation(t *testing.T) {
	for _, seedream := range []bool{false, true} {
		for _, legacy := range []bool{false, true} {
			t.Run(fmt.Sprintf("seedream=%t/legacy=%t", seedream, legacy), func(t *testing.T) {
				account := testOpenAIImageImagesAPIKeyAccount(nil)
				if seedream {
					account.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"seedream"}
				}
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(&imageTimingChunkReader{chunks: []string{`{"data":[{"b64_json":"aGVsbG8="}],"usage":{"output_tokens":11}}`}})}}
				svc := &OpenAIGatewayService{httpUpstream: upstream}
				task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, `{"model":"gpt-image-2","prompt":"draw"}`)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
				var result *OpenAIForwardResult
				var err error
				if legacy {
					result, err = svc.forwardOpenAIImagesAPIKey(context.Background(), c, account, task.Body, task.ToImagesRequest(), "")
				} else {
					image, imageErr := svc.ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
					err = imageErr
					if image != nil {
						result = openAIImageResultToForwardResult(task, image)
					}
				}
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Nil(t, result.StreamFirstEventMs)
				if seedream {
					require.Nil(t, result.FirstByteMs)
					require.Nil(t, result.FirstTokenMs)
				} else {
					require.NotNil(t, result.FirstByteMs)
					require.Nil(t, result.FirstTokenMs)
				}
				require.Equal(t, 11, result.Usage.OutputTokens)
			})
		}
	}
}

// Retain real TLS states so replay/proxy tests exercise connection identity,
// rather than synthesizing a handshake that never established a connection.
func seedreamTimingTLSConnections(t *testing.T) (tls.ConnectionState, net.Conn, tls.ConnectionState, net.Conn) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	t.Cleanup(server.Close)
	var states []tls.ConnectionState
	var conns []net.Conn
	for i := 0; i < 2; i++ {
		req, err := http.NewRequest(http.MethodGet, server.URL, nil)
		require.NoError(t, err)
		req.Close = true
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			conns = append(conns, info.Conn)
			states = append(states, info.Conn.(*tls.Conn).ConnectionState())
		}}))
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		_, err = io.Copy(io.Discard, resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
	return states[0], conns[0], states[1], conns[1]
}

func TestSeedreamAttemptTimingTraceBoundaries(t *testing.T) {
	state, conn, otherState, otherConn := seedreamTimingTLSConnections(t)
	req, err := http.NewRequest(http.MethodPost, "https://seedream.test", strings.NewReader("{}"))
	require.NoError(t, err)
	req, timing := traceSeedreamAttempt(req, seedreamTestAccount(), time.Now().Add(-time.Second))
	trace := httptrace.ContextClientTrace(req.Context())
	trace.GetConn("seedream.test")
	trace.TLSHandshakeDone(state, nil)
	timing.mu.Lock()
	want := int(timing.handshakes[seedreamTLSConnectionKey(state)].Sub(timing.start).Milliseconds())
	timing.mu.Unlock()
	trace.TLSHandshakeDone(otherState, nil)
	trace.GotConn(httptrace.GotConnInfo{Conn: conn})
	require.Equal(t, want, *timing.firstByte())
	trace.GetConn("replay")
	require.Nil(t, timing.firstByte())
	trace.TLSHandshakeDone(state, errors.New("failed handshake"))
	trace.GotConn(httptrace.GotConnInfo{Conn: conn})
	require.Nil(t, timing.firstByte())
	trace.TLSHandshakeDone(otherState, nil)
	trace.GotConn(httptrace.GotConnInfo{Conn: conn})
	require.Nil(t, timing.firstByte())
	trace.GotConn(httptrace.GotConnInfo{Conn: otherConn, Reused: true})
	require.NotNil(t, timing.firstByte())
	trace.GotConn(httptrace.GotConnInfo{})
	require.Nil(t, timing.firstByte())

	// Callback concurrency and snapshots must be race-safe.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			trace.TLSHandshakeDone(state, nil)
			trace.GotConn(httptrace.GotConnInfo{Conn: conn})
			_ = timing.firstByte()
		}()
	}
	wg.Wait()

	plain, err := http.NewRequest(http.MethodPost, "http://seedream.test", nil)
	require.NoError(t, err)
	plain, plainTiming := traceSeedreamAttempt(plain, seedreamTestAccount(), time.Now())
	plainTrace := httptrace.ContextClientTrace(plain.Context())
	plainTrace.TLSHandshakeDone(state, nil)
	plainTrace.GotConn(httptrace.GotConnInfo{Conn: conn, Reused: true})
	require.Nil(t, plainTiming.firstByte())
}
