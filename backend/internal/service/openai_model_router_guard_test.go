package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelRouterTransportOrdering(t *testing.T) {
	for _, direct := range []bool{false, true} {
		for _, tc := range []struct {
			name    string
			status  int
			model   string
			blocked bool
		}{
			{"blocked", http.StatusOK, "gpt-5.6-luna", true},
			{"accepted", http.StatusOK, "gpt-6-astra", false},
			{"HTTP error", http.StatusInternalServerError, "gpt-6-astra", false},
		} {
			t.Run(tc.name+map[bool]string{true: "/direct", false: "/plugin-fallback"}[direct], func(t *testing.T) {
				source := &routerCountBody{Reader: strings.NewReader(`{"status":"completed","model":"` + tc.model + `"}`)}
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {"application/json"}, "X-Codex-Turn-State": {"upstream-state"}}, Body: source}}
				settings := &SettingService{settingRepo: &modelRouterBlockRepo{values: map[string]string{}}}
				settings.refreshModelRouterBlockCache(routerBlockTestConfig())
				svc := &OpenAIGatewayService{settingService: settings, httpUpstream: upstream}
				account := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
				req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream/v1/responses", strings.NewReader(`{"model":"gpt-6-astra"}`))
				require.NoError(t, err)
				resp, err := svc.doOpenAIUpstreamWithRouterGuard(req, "", account, !direct)
				require.NoError(t, err)
				require.Equal(t, "upstream-state", resp.Header.Get(openAICodexTurnStateHeader))
				_, err = io.ReadAll(resp.Body)
				require.Equal(t, tc.blocked, IsModelRouterBlocked(err))
				require.NoError(t, resp.Body.Close())
				require.EqualValues(t, 1, source.closes.Load())
			})
		}
	}
}

func TestModelRouterTransportFailureCancelsRequest(t *testing.T) {
	for _, upstreamErr := range []error{context.Canceled, io.ErrUnexpectedEOF} {
		upstream := &httpUpstreamRecorder{err: upstreamErr}
		settings := &SettingService{settingRepo: &modelRouterBlockRepo{values: map[string]string{}}}
		settings.refreshModelRouterBlockCache(routerBlockTestConfig())
		svc := &OpenAIGatewayService{httpUpstream: upstream, settingService: settings}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream/v1/responses", strings.NewReader(`{"model":"gpt-6-astra"}`))
		require.NoError(t, err)
		_, err = svc.doOpenAIHTTPUpstream(req, "", &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth})
		require.ErrorIs(t, err, upstreamErr)
		require.ErrorIs(t, upstream.lastReq.Context().Err(), context.Canceled)
	}
}

func TestModelRouterErrorsBypassTransportPenalty(t *testing.T) {
	svc := &OpenAIGatewayService{}
	err := &ModelRouterBlockedError{RequestModel: "a", ResponseModel: "b"}
	require.Same(t, err, svc.handleOpenAIUpstreamTransportError(context.Background(), nil, nil, err, false))
}

func TestModelRouterPayloadInactiveSnapshot(t *testing.T) {
	for _, snapshot := range []*ModelRouterBlockSnapshot{nil, {}} {
		for _, event := range []bool{false, true} {
			for _, payload := range [][]byte{
				nil,
				[]byte(`not JSON`),
				[]byte(`{"type":"response.created","model":"gpt-5.6-luna","response":{"model":"gpt-5.6-luna"}}`),
			} {
				require.NoError(t, checkOpenAIModelRouterPayload(snapshot, "gpt-6-astra", payload, event, "request"))
			}
		}
	}
}

type routerCountBody struct {
	io.Reader
	closes atomic.Int32
}

func (b *routerCountBody) Close() error {
	b.closes.Add(1)
	if c, ok := b.Reader.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func routerGuardForTest(t *testing.T, source io.ReadCloser, responses bool) *openAIModelRouterBody {
	t.Helper()
	snapshot, err := CompileOpenAIModelRouterBlock(routerBlockTestConfig())
	require.NoError(t, err)
	return &openAIModelRouterBody{source: source, reader: bufio.NewReaderSize(source, 16), snapshot: snapshot, model: "gpt-6-astra", responses: responses, maxBytes: 1 << 20}
}

func TestModelRouterTerminalErrorBypassesTransportClassification(t *testing.T) {
	blocked := &ModelRouterBlockedError{RequestModel: "gpt-6-astra", ResponseModel: "gpt-5.6-luna"}
	svc := &OpenAIGatewayService{}
	require.Same(t, blocked, svc.handleOpenAIUpstreamTransportError(context.Background(), nil, nil, blocked, false))
	require.Same(t, blocked, newOpenAIUpstreamStreamReadError(blocked))
	require.False(t, shouldClassifyOpenAIUpstreamStreamReadError(blocked))
	require.Same(t, blocked, svc.newOpenAICompatBufferedReadFailoverError(nil, nil, nil, "", blocked))
}

func TestModelRouterGuardStopsCreatedBeforeCompleted(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	source := &routerCountBody{Reader: reader}
	guard := routerGuardForTest(t, source, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	guard.cancel = cancel
	done := make(chan error, 1)
	go func() {
		data, err := io.ReadAll(guard)
		if len(data) != 0 {
			done <- errors.New("blocked event escaped")
			return
		}
		done <- err
	}()
	_, err := writer.Write([]byte("event: response.created\r\ndata: {\"response\":{\n" +
		"data: \"id\":\"resp_block\",\"model\":\"gpt-5.6-luna\"}}\r\n\r\n"))
	require.NoError(t, err)
	select {
	case err := <-done:
		require.True(t, IsModelRouterBlocked(err))
	case <-time.After(time.Second):
		t.Fatal("waited for upstream completion")
	}
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.NoError(t, guard.Close())
	require.NoError(t, guard.Close())
	require.Equal(t, int32(1), source.closes.Load())
}

func TestModelRouterBridgeProcessorsDiscardCreated(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	paths := map[string]func(*http.Response, *gin.Context) (*OpenAIForwardResult, error){
		"chat buffered": func(r *http.Response, c *gin.Context) (*OpenAIForwardResult, error) {
			return svc.handleChatBufferedStreamingResponse(r, c, account, "alias", "alias", "gpt-6-astra", time.Now(), false)
		},
		"chat streaming": func(r *http.Response, c *gin.Context) (*OpenAIForwardResult, error) {
			return svc.handleChatStreamingResponse(context.Background(), r, c, account, "alias", "alias", "gpt-6-astra", time.Now(), 1, false)
		},
		"messages buffered": func(r *http.Response, c *gin.Context) (*OpenAIForwardResult, error) {
			return svc.handleAnthropicBufferedStreamingResponse(r, c, account, "alias", "alias", "gpt-6-astra", time.Now())
		},
		"messages streaming": func(r *http.Response, c *gin.Context) (*OpenAIForwardResult, error) {
			return svc.handleAnthropicStreamingResponse(context.Background(), r, c, account, "alias", "alias", "gpt-6-astra", time.Now())
		},
	}
	for name, process := range paths {
		t.Run(name, func(t *testing.T) {
			body := routerGuardForTest(t, io.NopCloser(strings.NewReader("data: {\"type\":\"response.created\",\"response\":{\"model\":\"gpt-5.6-luna\"}}\n\n")), true)
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: body}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			result, err := process(resp, c)
			require.True(t, IsModelRouterBlocked(err), "%v", err)
			require.Nil(t, result, "blocked requests must not expose billable results")
			require.Empty(t, rec.Body.String())
			require.False(t, c.Writer.Written())
		})
	}
}

func TestModelRouterGuardProtocols(t *testing.T) {
	for _, tc := range []struct {
		name, body         string
		responses, blocked bool
	}{
		{"responses JSON", `{"model":"gpt-5.6-luna"}`, true, true},
		{"chat JSON", `{"object":"chat.completion","model":"gpt-5.6-luna"}`, false, true},
		{"embeddings JSON", `{"object":"list","model":"gpt-5.6-luna"}`, false, true},
		{"images JSON", `{"model":"gpt-5.6-luna","data":[]}`, false, true},
		{"chat SSE", "data: {\"model\":\"gpt-5.6-luna\"}\n\n", false, true},
		{"nested tool", "data: {\"type\":\"response.output_item.done\",\"item\":{\"model\":\"gpt-5.6-luna\"}}\n\n", true, false},
		{"illegal event location", "data: {\"type\":\"response.output_text.delta\",\"response\":{\"model\":\"gpt-5.6-luna\"}}\n\n", true, false},
		{"exact model", "data: {\"type\":\"response.created\",\"response\":{\"model\":\"gpt-5.6-luna-suffix\"}}\n\n", true, false},
		{"JSON content", "{\"model\":\"ok\",\"output\":\"data: model gpt-5.6-luna\"}", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guard := routerGuardForTest(t, io.NopCloser(strings.NewReader(tc.body)), tc.responses)
			data, err := io.ReadAll(guard)
			require.Equal(t, tc.blocked, IsModelRouterBlocked(err))
			if tc.blocked {
				require.Empty(t, data)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.body, string(data))
			}
		})
	}
}

func TestModelRouterGuardLateModelAndLargeEvent(t *testing.T) {
	first := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r\"}}\n\n"
	first += "data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + strings.Repeat("x", 20000) + "\"}\n\n"
	last := "data: {\"type\":\"response.completed\",\"response\":{\"model\":\"gpt-5.6-luna\"}}\n\n"
	guard := routerGuardForTest(t, io.NopCloser(strings.NewReader(first+last)), true)
	data, err := io.ReadAll(guard)
	require.True(t, IsModelRouterBlocked(err))
	require.Equal(t, first, string(data))
}

func TestModelRouterGuardUsesFinalRequestAndPlatform(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformGrok} {
		t.Run(platform, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, "https://upstream/v1/responses", bytes.NewBufferString(`{"model":"gpt-6-astra"}`))
			require.NoError(t, err)
			require.Equal(t, "gpt-6-astra", openAIOutboundRequestModel(req))
			body := `{"model":"gpt-5.6-luna"}`
			resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
			snapshot, err := CompileOpenAIModelRouterBlock(routerBlockTestConfig())
			require.NoError(t, err)
			svc := &OpenAIGatewayService{}
			svc.guardOpenAIModelRouterResponse(req, resp, &Account{Platform: platform}, snapshot, openAIOutboundRequestModel(req))
			_, err = io.ReadAll(resp.Body)
			require.Equal(t, platform == PlatformOpenAI, IsModelRouterBlocked(err))
		})
	}
}

func TestModelRouterHTTPResponseProcessorsTerminate(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(strings.Join([]string{map[bool]string{true: "passthrough", false: "normal"}[passthrough], map[bool]string{true: "stream", false: "buffered"}[stream]}, "/"), func(t *testing.T) {
				source := &routerCountBody{Reader: strings.NewReader("data: {\"type\":\"response.created\",\"response\":{\"model\":\"gpt-5.6-luna\"}}\n\n")}
				resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: routerGuardForTest(t, source, true)}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				svc := &OpenAIGatewayService{}
				account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
				var err error
				if passthrough {
					if stream {
						_, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "alias", "gpt-6-astra")
					} else {
						_, err = svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, account, "alias", "gpt-6-astra")
					}
				} else {
					if stream {
						_, err = svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "alias", "gpt-6-astra")
					} else {
						_, err = svc.handleNonStreamingResponse(context.Background(), resp, c, account, "alias", "gpt-6-astra")
					}
				}
				require.True(t, IsModelRouterBlocked(err), "%v", err)
				require.Empty(t, recorder.Body.String())
				require.False(t, c.Writer.Written())
				require.Equal(t, int32(1), source.closes.Load())
			})
		}
	}
}
