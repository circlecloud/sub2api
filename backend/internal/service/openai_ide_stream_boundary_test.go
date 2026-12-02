//go:build unit

package service

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIIDEUpstreamEventFramesFiltered(t *testing.T) {
	for _, path := range []string{"responses", "passthrough", "raw_chat"} {
		for _, extension := range []string{
			"event: quotaBalanceEvent\nid: UPSTREAM_PRIVATE_ID\nretry: 1234\ndata: {\"quotaBalance\":42}\n\n",
			"event: queueEvent\ndata: {\"position\":2}\n\n",
			"data: {\"type\":\"quotaBalanceEvent\",\"quotaBalance\":42}\n\n",
			"id: UPSTREAM_PRIVATE_ID\r\nevent: queueEvent\r\ndata: {\r\ndata: \"position\":2}\r\n\r\n",
			"data: {\"position\":2}\nevent: queueEvent\n\n",
		} {
			t.Run(fmt.Sprintf("%s/%q", path, extension), func(t *testing.T) {
				content := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"queueEvent quotaBalanceEvent are ordinary text\",\"output_index\":0,\"content_index\":0}\n\n"
				terminal := "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ide\",\"status\":\"completed\",\"created_at\":1700000000,\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n"
				if path == "raw_chat" {
					content = "data: {\"id\":\"chat_ide\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"queueEvent quotaBalanceEvent are ordinary text\"}}]}\n\n"
					terminal = "data: {\"id\":\"chat_ide\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"tool_ide\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
				}
				run := func(wire string, blocked bool) string {
					svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}, settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: blocked}}
					account := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					local := "event: quotaBalanceEvent\ndata: {\"local\":\"LOCAL_IDE_BALANCE\"}\n\nevent: queueEvent\ndata: {\"local\":\"LOCAL_IDE_QUEUE\"}\n\n"
					written, err := c.Writer.WriteString(local)
					require.NoError(t, err)
					RecordOpenAIIDEStreamEventBytes(c, written)
					resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}
					switch path {
					case "responses":
						result, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
						require.NoError(t, err)
						require.Equal(t, 3, result.usage.InputTokens)
					case "passthrough":
						result, err := svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
						require.NoError(t, err)
						require.Equal(t, 3, result.usage.InputTokens)
					case "raw_chat":
						result, err := svc.streamRawChatCompletions(c.Request.Context(), c, resp, account, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), 0, knownOpenAIImageIntent(false))
						require.NoError(t, err)
						require.Equal(t, 3, result.Usage.InputTokens)
					}
					require.Contains(t, rec.Body.String(), "LOCAL_IDE_BALANCE")
					require.Contains(t, rec.Body.String(), "LOCAL_IDE_QUEUE")
					return rec.Body.String()
				}
				clean := content + terminal
				for _, beforeContent := range []bool{true, false} {
					wire := extension + clean
					if !beforeContent {
						wire = content + extension + terminal
					}
					require.Equal(t, run(clean, true), run(wire, true), "blocked upstream frame must leave no event/id/retry or delimiter bytes")
					require.Contains(t, run(wire, false), strings.TrimSpace(strings.Split(extension, "\n")[0]))
				}
			})
		}
	}
}

func TestOpenAIIDEConcatenatedUpstreamDocuments(t *testing.T) {
	const queue = `{"type":"queueEvent","position":2}`
	const quota = `{"type":"quotaBalanceEvent","quotaBalance":42}`
	const content = `{"type":"response.output_text.delta","delta":"retained content","output_index":0,"content_index":0}`
	const terminal = `{"type":"response.completed","response":{"id":"resp_ide","status":"completed","created_at":1700000000,"output":[],"usage":{"input_tokens":3,"output_tokens":2}}}`
	for _, path := range []string{"responses", "passthrough"} {
		for _, documents := range [][]string{{queue, terminal}, {terminal, queue}, {content, quota, terminal}, {quota, content, terminal}} {
			t.Run(path+"/"+strings.Join(documents, "+"), func(t *testing.T) {
				svc := &OpenAIGatewayService{cfg: &config.Config{}, settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: true}}
				account := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
				run := func(wire string) string {
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}
					if path == "responses" {
						result, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
						require.NoError(t, err)
						require.Equal(t, 3, result.usage.InputTokens)
						require.Equal(t, 2, result.usage.OutputTokens)
					} else {
						result, err := svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
						require.NoError(t, err)
						require.Equal(t, 3, result.usage.InputTokens)
						require.Equal(t, 2, result.usage.OutputTokens)
					}
					return rec.Body.String()
				}
				var clean strings.Builder
				for _, document := range documents {
					if document == queue || document == quota {
						continue
					}
					clean.WriteString("event: " + effectiveOpenAISSEEventType([]byte(document), "") + "\ndata: " + document + "\n\n")
				}
				require.Equal(t, run(clean.String()), run("data: "+strings.Join(documents, "")+"\n\n"))
			})
		}
	}
}

func TestOpenAIIDEFilteredActivityKeepsReadClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		writesDone := make(chan error, 1)
		go func() {
			for range 8 {
				time.Sleep(250 * time.Millisecond)
				if _, err := io.WriteString(writer, "event: queueEvent\ndata: {}\n\n"); err != nil {
					writesDone <- err
					return
				}
			}
			_, err := io.WriteString(writer, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"retained\",\"output_index\":0,\"content_index\":0}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ide\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n")
			writesDone <- err
		}()
		svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}}, settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: true}}
		account := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		start := time.Now()
		resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}
		result, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, start, "gpt-5.4", "gpt-5.4")
		require.NoError(t, err)
		require.NoError(t, <-writesDone)
		require.NotNil(t, result.firstTokenMs)
		require.GreaterOrEqual(t, *result.firstTokenMs, 2000, "extension reads are activity, not model output")
		require.NotContains(t, rec.Body.String(), "queueEvent")
		require.Contains(t, rec.Body.String(), "retained")
	})
}

func TestOpenAIIDEExcelUpstreamEventsBeforeValidation(t *testing.T) {
	for _, mode := range []string{"stream", "hidden"} {
		for _, blocked := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/blocked=%t", mode, blocked), func(t *testing.T) {
				extension := "event: quotaBalanceEvent\nid: upstream-ide\nretry: 1234\ndata: {\"quotaBalance\":42}\n\nevent: queueEvent\ndata: {\"position\":2}\n\n"
				response := excelCompletedResponse([]any{})
				response["created_at"] = 1700000000
				wire := extension + excelFrame(t, map[string]any{"type": "response.completed", "response": response})
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					_, _ = io.Copy(io.Discard, req.Body)
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, ContentLength: int64(len(wire)), Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				gateway := excelPublicTestService(t, transport)
				gateway.settingService = excelRuntimeSettings(t, "[]", "50", "error")
				require.NoError(t, gateway.settingService.settingRepo.Set(t.Context(), SettingKeyIDEExtensionBlockUpstreamEvents, fmt.Sprint(blocked)))
				if mode == "hidden" {
					require.NoError(t, gateway.settingService.settingRepo.Set(t.Context(), SettingKeyOpenAIExcelProtocolRepairEnabled, "true"))
				}
				account := excelTestAccount()
				detail, output := excelDashboardTestDetail(t, func(c *gin.Context) {
					result, err := gateway.forwardExcelResponses(c.Request.Context(), c, account, excelJSON(t, excelRepairIngressRequest("responses", true)), "responses", "")
					if blocked {
						require.NoError(t, err)
						require.True(t, result.StreamCompleted)
					} else {
						require.Error(t, err, "Excel keeps its existing unknown-event validation when filtering is off")
					}
				})
				if blocked {
					require.NotContains(t, output.Body.String(), "quotaBalanceEvent")
					require.NotContains(t, output.Body.String(), "queueEvent")
					require.False(t, detail.HasError, "%+v", detail.Errors)
					require.Equal(t, int64(len(wire)), detail.Attempts[0].Response.Size, "Dashboard keeps raw upstream extension bytes")
					require.Contains(t, []string{exceldashboard.StateComplete, exceldashboard.StateEndedAfterTerminal}, detail.Attempts[0].Response.State)
				}
			})
		}
	}
}

func TestOpenAIIDEEventsPreserveAttemptOutputBoundary(t *testing.T) {
	for _, path := range []string{"responses", "passthrough", "messages", "chat", "raw_chat"} {
		for _, content := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/content=%v", path, content), func(t *testing.T) {
				svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
				account := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				c.Header("Content-Type", "text/event-stream")
				written, err := c.Writer.Write([]byte("event: quota_balance\ndata: {\"balance\":42}\n\n"))
				require.NoError(t, err)
				RecordOpenAIIDEStreamEventBytes(c, written)
				c.Writer.Flush()
				prelude := rec.Body.String()
				stream := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ide\",\"model\":\"actual-model\"}}\n\n"
				if !content && (path == "chat" || path == "raw_chat") {
					stream = "" // A translated role chunk is already attempt output on chat paths.
				}
				if content {
					if path == "raw_chat" {
						stream = "data: {\"id\":\"chat_ide\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello-ide\"}}]}\n\n"
					} else {
						stream += "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello-ide\",\"output_index\":0,\"content_index\":0}\n\n"
					}
				}
				stream += "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"status_code\":503,\"type\":\"server_error\",\"message\":\"temporary upstream error\"}}}\n\n"
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
				var forwardErr error
				switch path {
				case "responses":
					_, forwardErr = svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "client-model", "actual-model")
				case "passthrough":
					_, forwardErr = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "client-model", "actual-model")
				case "messages":
					_, forwardErr = svc.handleAnthropicStreamingResponse(c.Request.Context(), resp, c, account, "client-model", "actual-model", "actual-model", time.Now())
				case "chat":
					_, forwardErr = svc.handleChatStreamingResponse(c.Request.Context(), resp, c, account, "client-model", "actual-model", "actual-model", time.Now(), 0, false)
				case "raw_chat":
					_, forwardErr = svc.streamRawChatCompletions(c.Request.Context(), c, resp, account, "client-model", "actual-model", "actual-model", nil, nil, time.Now(), 0, knownOpenAIImageIntent(false))
				}
				require.Error(t, forwardErr)
				var failover *UpstreamFailoverError
				if !content {
					require.ErrorAs(t, forwardErr, &failover)
					require.Equal(t, prelude, rec.Body.String(), "failed attempts must not append semantic output to IDE events")
				} else {
					require.False(t, errors.As(forwardErr, &failover), "content must never be replayed after the attempt boundary")
					require.Equal(t, 1, strings.Count(rec.Body.String(), "hello-ide"))
				}
				require.Equal(t, http.StatusOK, rec.Code, "IDE events have already committed SSE headers")
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: quota_balance"))
			})
		}
	}
}

func TestOpenAIIDEBufferedSSEFailureKeepsPrelude(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprint(passthrough), func(t *testing.T) {
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			account := &Account{ID: 95, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			written, err := c.Writer.Write([]byte("event: quota_balance\ndata: {\"balance\":42}\n\n"))
			require.NoError(t, err)
			RecordOpenAIIDEStreamEventBytes(c, written)
			prelude := rec.Body.String()
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"status_code\":503,\"message\":\"temporary upstream error\"}}}\n\n"))}
			if passthrough {
				_, err = svc.handleNonStreamingResponsePassthrough(c.Request.Context(), resp, c, account, "client", "actual-model")
			} else {
				_, err = svc.handleNonStreamingResponse(c.Request.Context(), resp, c, account, "client", "actual-model")
			}
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, prelude, rec.Body.String())
		})
	}
}

func TestOpenAIIDEAttemptBoundaryPreservesContentAndCommittedErrors(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	written, err := c.Writer.Write([]byte("event: quota_balance\ndata: {}\n\n"))
	require.NoError(t, err)
	RecordOpenAIIDEStreamEventBytes(c, written)
	beginOpenAIStreamAttemptOutput(c)
	require.False(t, openAIStreamClientOutputStarted(c, false))
	written, err = c.Writer.Write([]byte(": ping\n\n"))
	require.NoError(t, err)
	recordOpenAIStreamKeepaliveBytes(c, written)
	require.False(t, openAIStreamClientOutputStarted(c, false))
	require.True(t, openAIStreamClientOutputStarted(c, true))
	_, err = c.Writer.Write([]byte("data: {\"delta\":\"hello\"}\n\n"))
	require.NoError(t, err)
	require.True(t, openAIStreamClientOutputStarted(c, false))
	beginOpenAIStreamAttemptOutput(c)
	require.True(t, openAIStreamClientOutputStarted(c, false), "new attempt bookkeeping must preserve actual model output")
	MarkResponseCommitted(c)
	require.True(t, openAIStreamClientOutputStarted(c, false), "terminal delivery must stay irreversible across attempt bookkeeping")
}

func TestOpenAIIDEAttemptBoundaryRequiresLocalEventProvenance(t *testing.T) {
	for _, prefix := range []string{"partial\n", "event: quotaBalanceEvent\ndata: {}\n\n"} {
		t.Run(prefix, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			_, err := c.Writer.Write([]byte(prefix))
			require.NoError(t, err)
			beginOpenAIStreamAttemptOutput(c)
			require.True(t, openAIStreamClientOutputStarted(c, false), "unmarked bytes are never a replayable IDE prefix")
			written, err := c.Writer.Write([]byte("event: queueEvent\ndata: {}\n\n"))
			require.NoError(t, err)
			RecordOpenAIIDEStreamEventBytes(c, written)
			beginOpenAIStreamAttemptOutput(c)
			require.True(t, openAIStreamClientOutputStarted(c, false), "later IDE events cannot reclassify earlier model output")
		})
	}
}
