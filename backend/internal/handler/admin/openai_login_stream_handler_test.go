package admin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAILoginStreamEncodeLogResultAndDone(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, encodeOpenAILoginStreamEvent(&buf, "log", service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "start", Level: "info"}))
	require.NoError(t, encodeOpenAILoginStreamEvent(&buf, "result", map[string]any{"account": map[string]any{"id": float64(1)}}))
	require.NoError(t, encodeOpenAILoginStreamEvent(&buf, "done", map[string]any{"ok": true}))

	out := buf.String()
	require.Contains(t, out, "event: log\n")
	require.Contains(t, out, "\n\nevent: result\n")
	require.True(t, strings.HasSuffix(out, "\n\n"))

	frames := parseOpenAILoginStreamFrames(t, out)
	require.Equal(t, "log", frames[0].event)
	require.Equal(t, "phase", frames[0].data["type"])
	require.Equal(t, "result", frames[1].event)
	require.Equal(t, float64(1), frames[1].data["account"].(map[string]any)["id"])
	require.Equal(t, "done", frames[2].event)
}

func TestOpenAILoginStreamErrorPayload(t *testing.T) {
	err := infraerrors.New(409, "OPENAI_LOGIN_TEST", "failed").WithMetadata(map[string]string{
		"phase":            "start",
		"page_type":        "email_otp_verification",
		"upstream_error":   "wrong_email_otp_code",
		"upstream_url":     "https://example.test/callback?code=secret-code&state=ok",
		"upstream_message": "Wrong code. Please check it and try again.",
	})
	payload := openAILoginStreamErrorPayload(err)
	require.Equal(t, int32(409), payload["status"])
	require.Equal(t, "OPENAI_LOGIN_TEST", payload["reason"])
	require.Equal(t, "Wrong code. Please check it and try again.", payload["message"])
	require.Equal(t, map[string]string{
		"phase":            "start",
		"page_type":        "email_otp_verification",
		"upstream_error":   "wrong_email_otp_code",
		"upstream_url":     "https://example.test/callback?code=%5BREDACTED%5D&state=%5BREDACTED%5D",
		"upstream_message": "Wrong code. Please check it and try again.",
	}, payload["metadata"])
}

func TestOpenAILoginStreamSIWCStateRedactionPreservesInteraction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
	streamOpenAILoginWithHeartbeat(ctx, func(runCtx context.Context) (*service.Account, error) {
		service.EmitOpenAILoginFlowEvent(runCtx, service.OpenAILoginFlowLogEvent{
			Type: "phase", Phase: "workspace_required", SessionID: "synthetic-local-interaction", ChallengeID: "synthetic-local-challenge",
			Metadata: map[string]string{"session_id": "synthetic-local-interaction", "auth_session_id": "synthetic-upstream-auth-session", "context": "synthetic-opaque-context", "continue_url": "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state"},
		})
		return &service.Account{ID: 42, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc"}}, nil
	}, time.Hour)
	body := recorder.Body.String()
	require.Contains(t, body, "synthetic-local-interaction")
	require.Contains(t, body, "synthetic-local-challenge")
	for _, sensitive := range []string{"synthetic-upstream-auth-session", "synthetic-opaque-context", "synthetic-code", "synthetic-state"} {
		require.NotContains(t, body, sensitive)
	}
	frames := parseOpenAILoginStreamFrames(t, body)
	require.Equal(t, "result", frames[len(frames)-2].event)
	require.Equal(t, float64(42), frames[len(frames)-2].data["account"].(map[string]any)["id"])
}

// Exercise actual HTTP framing and flushing while authorization is waiting for input.
func TestOpenAILoginStreamHeartbeatNetwork(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, http2 := range []bool{false, true} {
		for _, fail := range []bool{false, true} {
			name := "http1"
			if http2 {
				name = "http2"
			}
			if fail {
				name += "/error"
			} else {
				name += "/success"
			}
			t.Run(name, func(t *testing.T) {
				release := make(chan struct{})
				var once sync.Once
				finish := func() { once.Do(func() { close(release) }) }
				defer finish()
				router := gin.New()
				router.POST("/stream", func(c *gin.Context) {
					streamOpenAILoginWithHeartbeat(c, func(ctx context.Context) (*service.Account, error) {
						service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "otp_required", Phase: "waiting"})
						var logs sync.WaitGroup
						for i := 0; i < 8; i++ {
							logs.Add(1)
							go func() {
								defer logs.Done()
								for j := 0; j < 10; j++ {
									service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "waiting"})
								}
							}()
						}
						logs.Wait()
						select {
						case <-release:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
						if fail {
							return nil, errors.New("authorization failed")
						}
						return &service.Account{ID: 42}, nil
					}, 5*time.Millisecond)
				})
				server := httptest.NewUnstartedServer(router)
				server.EnableHTTP2 = http2
				server.StartTLS()
				defer server.Close()
				client := server.Client()
				client.Timeout = 5 * time.Second
				resp, err := client.Post(server.URL+"/stream", "application/json", nil)
				require.NoError(t, err)
				defer resp.Body.Close()
				if http2 {
					require.Equal(t, 2, resp.ProtoMajor)
				} else {
					require.Equal(t, 1, resp.ProtoMajor)
				}
				require.Empty(t, resp.Header.Get("Connection"))
				require.Empty(t, resp.Header.Get("Transfer-Encoding"))
				require.Equal(t, "no", resp.Header.Get("X-Accel-Buffering"))
				reader := bufio.NewReader(resp.Body)
				var raw strings.Builder
				beats := 0
				for beats < 4 {
					line, err := reader.ReadString('\n')
					require.NoError(t, err)
					raw.WriteString(line)
					if line == ": heartbeat\n" {
						beats++
					}
				}
				require.Contains(t, raw.String(), "otp_required")
				finish()
				rest, err := io.ReadAll(reader)
				require.NoError(t, err)
				raw.Write(rest)
				frames := parseOpenAILoginStreamFrames(t, strings.ReplaceAll(raw.String(), ": heartbeat\n\n", ""))
				require.Len(t, frames, 83)
				require.Equal(t, "done", frames[len(frames)-1].event)
				require.Equal(t, !fail, frames[len(frames)-1].data["ok"])
				terminal := "result"
				if fail {
					terminal = "error"
				}
				require.Equal(t, terminal, frames[len(frames)-2].event)
				doneJSON, err := json.Marshal(map[string]bool{"ok": !fail})
				require.NoError(t, err)
				require.True(t, strings.HasSuffix(raw.String(), "event: done\ndata: "+string(doneJSON)+"\n\n"))
			})
		}
	}
}

func TestOpenAILoginStreamDisconnectCancelsFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, http2 := range []bool{false, true} {
		name := "http1"
		if http2 {
			name = "http2"
		}
		t.Run(name, func(t *testing.T) {
			cleaned := make(chan struct{})
			returned := make(chan struct{})
			router := gin.New()
			router.POST("/stream", func(c *gin.Context) {
				defer close(returned)
				streamOpenAILoginWithHeartbeat(c, func(ctx context.Context) (*service.Account, error) {
					defer close(cleaned)
					<-ctx.Done()
					return nil, ctx.Err()
				}, 5*time.Millisecond)
			})
			server := httptest.NewUnstartedServer(router)
			server.EnableHTTP2 = http2
			server.StartTLS()
			defer server.Close()
			client := server.Client()
			client.Timeout = 5 * time.Second
			resp, err := client.Post(server.URL+"/stream", "application/json", nil)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			select {
			case <-returned:
			case <-time.After(3 * time.Second):
				t.Fatal("handler did not stop after disconnect")
			}
			select {
			case <-cleaned:
			default:
				t.Fatal("handler returned before authorization cleanup")
			}
		})
	}
}

type openAILoginIdleTimeoutConn struct {
	net.Conn
	idle time.Duration
}

func (c *openAILoginIdleTimeoutConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func TestOpenAILoginStreamHeartbeatThroughIdleProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, heartbeat := range []bool{false, true} {
		name := "silent_flow_times_out"
		interval := time.Hour
		if heartbeat {
			name = "heartbeat_keeps_waiting_flow_open"
			interval = 20 * time.Millisecond
		}
		t.Run(name, func(t *testing.T) {
			cleaned := make(chan struct{})
			router := gin.New()
			router.POST("/stream", func(c *gin.Context) {
				streamOpenAILoginWithHeartbeat(c, func(ctx context.Context) (*service.Account, error) {
					defer close(cleaned)
					timer := time.NewTimer(750 * time.Millisecond)
					defer timer.Stop()
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-timer.C:
						return &service.Account{ID: 42}, nil
					}
				}, interval)
			})
			upstream := httptest.NewServer(router)
			defer upstream.Close()
			target, err := url.Parse(upstream.URL)
			require.NoError(t, err)
			transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return &openAILoginIdleTimeoutConn{Conn: conn, idle: 250 * time.Millisecond}, nil
			}}
			defer transport.CloseIdleConnections()
			proxy := httputil.NewSingleHostReverseProxy(target)
			proxy.Transport = transport
			proxy.ErrorLog = log.New(io.Discard, "", 0)
			server := httptest.NewServer(proxy)
			defer server.Close()
			client := server.Client()
			client.Timeout = 5 * time.Second
			resp, err := client.Post(server.URL+"/stream", "application/json", nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if heartbeat {
				require.NoError(t, err)
				require.Contains(t, string(body), "event: done\ndata: {\"ok\":true}")
				require.Greater(t, strings.Count(string(body), ": heartbeat"), 3)
			} else {
				require.Error(t, err)
				require.NotContains(t, string(body), "event: done")
			}
			select {
			case <-cleaned:
			case <-time.After(3 * time.Second):
				t.Fatal("authorization was not cleaned up")
			}
		})
	}
}

func TestOpenAILoginStreamIgnoresLateLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
	var flowCtx context.Context
	streamOpenAILoginWithHeartbeat(c, func(ctx context.Context) (*service.Account, error) {
		flowCtx = ctx
		return &service.Account{ID: 42}, nil
	}, time.Millisecond)
	before := w.Body.String()
	service.EmitOpenAILoginFlowEvent(flowCtx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "late"})
	require.Equal(t, before, w.Body.String())
	require.ErrorIs(t, flowCtx.Err(), context.Canceled)
}

type openAILoginFailingStreamWriter struct {
	*httptest.ResponseRecorder
	failWrite      bool
	failFlush      bool
	flushes        int
	failFlushAfter int
}

func (w *openAILoginFailingStreamWriter) Write(p []byte) (int, error) {
	if w.failWrite {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func (w *openAILoginFailingStreamWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *openAILoginFailingStreamWriter) FlushError() error {
	w.flushes++
	if w.failFlush || (w.failFlushAfter > 0 && w.flushes >= w.failFlushAfter) {
		return io.ErrClosedPipe
	}
	w.ResponseRecorder.Flush()
	return nil
}

func TestOpenAILoginStreamHeartbeatFailureCancelsWaitingFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := &openAILoginFailingStreamWriter{ResponseRecorder: httptest.NewRecorder(), failFlushAfter: 2}
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
	streamOpenAILoginWithHeartbeat(c, func(ctx context.Context) (*service.Account, error) {
		select {
		case <-ctx.Done():
			require.ErrorIs(t, ctx.Err(), context.Canceled)
		case <-time.After(3 * time.Second):
			t.Error("heartbeat failure did not cancel waiting authorization")
		}
		return nil, ctx.Err()
	}, time.Millisecond)
	require.Equal(t, 2, w.flushes)
	require.NotContains(t, w.Body.String(), "event: done")
}

func TestOpenAILoginStreamInitialFailureDoesNotStartFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := &openAILoginFailingStreamWriter{ResponseRecorder: httptest.NewRecorder(), failWrite: true}
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
	streamOpenAILoginWithHeartbeat(c, func(context.Context) (*service.Account, error) {
		t.Error("authorization started after initial write failed")
		return nil, errors.New("unreachable")
	}, time.Millisecond)
	require.Empty(t, w.Body.String())
}

func TestOpenAILoginStreamWriteFailureCancelsFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, flush := range []bool{false, true} {
		w := &openAILoginFailingStreamWriter{ResponseRecorder: httptest.NewRecorder()}
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
		streamOpenAILoginWithHeartbeat(c, func(ctx context.Context) (*service.Account, error) {
			// The initial comment was delivered. Fail the next serialized write.
			w.failWrite = !flush
			w.failFlush = flush
			service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "waiting"})
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			return nil, ctx.Err()
		}, time.Hour)
		require.NotContains(t, w.Body.String(), "event: done")
	}
}

type openAILoginStreamFrame struct {
	event string
	data  map[string]any
}

func parseOpenAILoginStreamFrames(t *testing.T, raw string) []openAILoginStreamFrame {
	t.Helper()
	chunks := strings.Split(strings.TrimSpace(raw), "\n\n")
	frames := make([]openAILoginStreamFrame, 0, len(chunks))
	for _, chunk := range chunks {
		if strings.HasPrefix(chunk, ":") || chunk == "" {
			continue
		}
		lines := strings.Split(chunk, "\n")
		require.Len(t, lines, 2)
		require.True(t, strings.HasPrefix(lines[0], "event: "))
		require.True(t, strings.HasPrefix(lines[1], "data: "))
		var data map[string]any
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "data: ")), &data))
		frames = append(frames, openAILoginStreamFrame{event: strings.TrimPrefix(lines[0], "event: "), data: data})
	}
	return frames
}
