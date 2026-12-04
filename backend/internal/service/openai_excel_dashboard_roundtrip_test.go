package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExcelDashboardForcedResponsesImageCapture(t *testing.T) {
	const body = `{"model":"gpt-6.1-sol","input":"draw a cat","tools":[{"type":"image_generation","model":"gpt-image-2"}],"tool_choice":{"type":"image_generation"}}`
	for _, kind := range []exceldashboard.CaptureKind{exceldashboard.CaptureText, exceldashboard.CaptureImage} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				require.True(t, IsExcelImagesEndpoint(req.URL.Path), req.URL.Path)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))}, nil
			}}
			gateway := excelImageServiceFixture(transport)
			account := excelImageAccountFixture()
			router := gin.New()
			router.POST("/v1/responses", store.Middleware(kind), func(c *gin.Context) {
				exceldashboard.SetClientRequest(c.Request.Context(), []byte(body), "application/json")
				task, err := BuildOpenAIForcedImageToolTask(OpenAIImageProtocolResponses, []byte(body))
				require.NoError(t, err)
				ctx := WithOpenAIForcedImageToolTask(WithOpenAIImageGenerationToolMode(c.Request.Context(), OpenAIImageGenerationToolForced), task)
				c.Request = c.Request.WithContext(ctx)
				StartExcelDashboardToolAccount(ctx, account)
				require.Equal(t, kind == exceldashboard.CaptureImage, exceldashboard.Active(ctx))
				result, err := gateway.Forward(ctx, c, account, []byte(body))
				require.NoError(t, err)
				require.Equal(t, 1, result.ImageCount)
				require.Equal(t, 10, result.Usage.InputTokens)
				require.Equal(t, 20, result.Usage.OutputTokens)
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "image_generation_call")
			require.Equal(t, 1, transport.calls)
			page, err := store.List(t.Context(), false, "", 1, 10)
			require.NoError(t, err)
			if kind == exceldashboard.CaptureImage {
				require.Equal(t, 1, page.Total)
			} else {
				require.Zero(t, page.Total)
			}
		})
	}
}

// Pause only after the complete terminal frame reaches the real HTTP writer.
// The client then closes its request before the gateway can finish settling it.
type excelDashboardCompletionFlushWriter struct {
	gin.ResponseWriter
	ctx    context.Context
	body   strings.Builder
	paused bool
}

func (w *excelDashboardCompletionFlushWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.body.Write(p[:n])
	return n, err
}

func (w *excelDashboardCompletionFlushWriter) WriteString(text string) (int, error) {
	return w.Write([]byte(text))
}

func (w *excelDashboardCompletionFlushWriter) FlushObserved() error {
	if err := httputil.FlushResponseWriter(w.ResponseWriter); err != nil {
		return err
	}
	body := w.body.String()
	if !w.paused && (strings.Contains(body, `"type":"response.completed"`) || strings.Contains(body, "event: response.completed")) && strings.HasSuffix(body, "\n\n") {
		w.paused = true
		<-w.ctx.Done()
	}
	return nil
}

func (w *excelDashboardCompletionFlushWriter) Flush() { _ = w.FlushObserved() }

type excelDashboardFinalEOFReader struct{ *strings.Reader }

func (r excelDashboardFinalEOFReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == nil && r.Reader.Len() == 0 {
		err = io.EOF
	}
	return n, err
}

func TestExcelDashboardClientCompletionAfterCancel(t *testing.T) {
	for _, mode := range []string{"plain", "non_guarded", "stream", "hidden", "stream_eof", "stream_multiline", "stream_multiline_data_only"} {
		t.Run(mode, func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			defer store.Close()
			message := map[string]any{"type": "message", "id": "msg_completion", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": strings.Repeat("办公 completed payload ", 400), "annotations": []any{}}}}
			response := excelCompletedResponse([]any{message})
			response["created_at"] = 1700000000
			wire := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
			if mode == "stream_multiline" {
				wire = ": heartbeat\r\n\r\nid: final\r\nretry: 1000\r\nevent: response.completed\r\ndata: {\"response\":\r\ndata: " + string(excelJSON(t, response)) + "}\r\n\r\n"
			} else if mode == "stream_multiline_data_only" {
				wire = "data: {\"type\":\"response.completed\",\"response\":" + string(excelJSON(t, response)) + ",\ndata: \"sequence_number\":1}\n\n"
			}
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				_, _ = io.Copy(io.Discard, req.Body)
				var source io.Reader = strings.NewReader(wire)
				if mode == "stream_eof" || strings.HasPrefix(mode, "stream_multiline") {
					source = excelDashboardFinalEOFReader{strings.NewReader(wire)}
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, ContentLength: int64(len(wire)), Body: io.NopCloser(source)}, nil
			}}
			gateway := excelPublicTestService(t, transport)
			if mode == "hidden" {
				excelEnableProtocolRepair(t, gateway)
			}
			account := excelTestAccount()
			settled := make(chan struct{})
			results := make(chan error, 1)
			var observedWriter *excelDashboardCompletionFlushWriter
			router := gin.New()
			router.POST("/v1/responses", store.Middleware(exceldashboard.CaptureText), func(c *gin.Context) {
				ctx := c.Request.Context()
				exceldashboard.Start(ctx, account.ID, "Excel")
				observedWriter = &excelDashboardCompletionFlushWriter{ResponseWriter: c.Writer, ctx: ctx}
				c.Writer = observedWriter
				if mode == "plain" || mode == "non_guarded" {
					plain := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
					if mode == "non_guarded" {
						plain.Platform = PlatformGrok
					}
					_, err := gateway.handleStreamingResponse(ctx, &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, c, plain, time.Now(), "gpt-5.6-sol", "gpt-5.6-sol")
					results <- err
					return
				}
				body, err := io.ReadAll(c.Request.Body)
				if err != nil {
					results <- err
					return
				}
				_, err = gateway.forwardExcelResponses(ctx, c, account, body, "responses", "")
				results <- err
			})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				router.ServeHTTP(w, r)
				close(settled)
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/responses", strings.NewReader(string(excelJSON(t, excelRepairIngressRequest("responses", true)))))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			client, err := server.Client().Do(req)
			require.NoError(t, err)
			reader := bufio.NewReader(client.Body)
			var received strings.Builder
			var parser openAICompatSSEFrameParser
			for {
				line, err := reader.ReadString('\n')
				require.NoError(t, err, "received=%s%s", received.String(), line)
				received.WriteString(line)
				frame, complete := parser.AddLine(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
				if complete && effectiveOpenAISSEEventType([]byte(frame.Data), frame.EventType) == "response.completed" {
					break
				}
			}
			require.Greater(t, received.Len(), 4096)
			cancel()
			require.NoError(t, client.Body.Close())
			select {
			case <-settled:
			case <-time.After(5 * time.Second):
				t.Fatal("gateway did not settle after terminal delivery and client cancellation")
			}
			require.True(t, observedWriter.paused, "client cancellation must precede handler settlement")
			forwardErr := <-results
			if mode != "plain" && mode != "non_guarded" {
				require.ErrorIs(t, forwardErr, context.Canceled, "business cancellation return is preserved")
			} else {
				require.NoError(t, forwardErr)
			}
			page, err := store.List(t.Context(), false, "", 1, 10)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			detail, err := store.Detail(t.Context(), page.Items[0].ID)
			require.NoError(t, err)
			require.Equal(t, exceldashboard.StateComplete, detail.ClientResponse.State, "%+v", detail.Errors)
			require.Equal(t, int64(received.Len()), detail.ClientResponse.Size)
			require.Equal(t, detail.ClientResponse.Size, detail.ClientResponse.StoredSize)
			require.False(t, detail.HasError, "%+v", detail)
			for _, attempt := range detail.Attempts {
				require.Contains(t, []string{exceldashboard.StateComplete, exceldashboard.StateEndedAfterTerminal}, attempt.Response.State)
			}
			require.Empty(t, detail.Errors)
		})
	}
}

func TestExcelDashboardRoundTripRetainsRepairedToolError(t *testing.T) {
	const (
		requestID      = "excel-dashboard-repaired-tool"
		requestPath    = "/v1/responses"
		dashboardPath  = "/api/v1/admin/excel-dashboard"
		originalCallID = "dashboard_original_call"
		acceptedCallID = "dashboard_repaired_call"
		argument       = "literal \"办公\" text\n  "
	)
	store, err := exceldashboard.Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	// The first tool serializes its argument object as a string. The format
	// repair must preserve the operation and the argument value byte for byte.
	original := excelRepairTestCall(t, originalCallID, argument, false)
	accepted := excelRepairTestCall(t, acceptedCallID, argument, true)
	upstreamResponses := []string{
		excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{original})}),
		excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{accepted})}),
	}
	var upstreamRequests [][]byte
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		index := len(upstreamRequests)
		upstreamRequests = append(upstreamRequests, body)
		if index >= len(upstreamResponses) {
			return nil, fmt.Errorf("unexpected Excel upstream attempt %d", index+1)
		}
		wire := upstreamResponses[index]
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": {"text/event-stream"}},
			ContentLength: int64(len(wire)),
			Body:          io.NopCloser(strings.NewReader(wire)),
		}, nil
	}}
	gateway := excelPublicTestService(t, transport)
	excelEnableProtocolRepair(t, gateway)
	require.NoError(t, gateway.settingService.settingRepo.Set(t.Context(), SettingKeyOpenAIExcelToolTransport, `{"default":"json","models":{}}`))

	account := excelTestAccount()
	account.Name = "dashboard Excel account"
	payload := excelRepairIngressRequest("responses", false)
	payload["prompt_cache_key"] = t.Name()
	payload["tools"] = []any{map[string]any{
		"type": "function", "name": "script", "parameters": map[string]any{
			"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}, "required": []any{"code"},
		},
	}}
	jsonBody, err := json.MarshalIndent(payload, "", "  ")
	require.NoError(t, err)
	clientRequest := "\xef\xbb\xbf" + string(jsonBody) + "\n"

	router := gin.New()
	store.RegisterAdminRoutes(router.Group("/api/v1/admin"))
	router.POST(requestPath, store.Middleware(exceldashboard.CaptureText), func(c *gin.Context) {
		ctx := c.Request.Context()
		contentType := c.GetHeader("Content-Type")
		readCtx := httputil.WithRequestWireBodyObserver(ctx, func(wire []byte) {
			exceldashboard.SetClientRequestWire(ctx, wire, contentType, "")
		})
		body, err := httputil.ReadLenientJSONRequestBodyWithPrealloc(c.Request.WithContext(readCtx), 1<<20)
		require.NoError(t, err)
		result, err := gateway.forwardExcelResponses(ctx, c, account, body, "responses", "")
		require.NoError(t, err)
		require.True(t, result.StreamCompleted)
	})
	request := httptest.NewRequest(http.MethodPost, requestPath, strings.NewReader(clientRequest))
	request.Header.Set("Content-Type", "application/json")
	request = request.WithContext(context.WithValue(request.Context(), ctxkey.RequestID, requestID))
	client := httptest.NewRecorder()
	router.ServeHTTP(client, request)
	require.Equal(t, http.StatusOK, client.Code, client.Body.String())
	require.Len(t, upstreamRequests, 2)
	clientOutput := gjson.GetBytes(client.Body.Bytes(), "output").Array()
	require.Len(t, clientOutput, 1, client.Body.String())
	require.Equal(t, acceptedCallID, clientOutput[0].Get("call_id").String())
	require.Equal(t, "script", clientOutput[0].Get("name").String())
	require.JSONEq(t, string(excelJSON(t, map[string]any{"code": argument})), clientOutput[0].Get("arguments").String())

	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	}
	var list struct{ Data exceldashboard.Page }
	require.NoError(t, json.Unmarshal(get(dashboardPath+"?view=errors&request_id="+requestID).Body.Bytes(), &list))
	require.Equal(t, 1, list.Data.Total)
	require.Len(t, list.Data.Items, 1)
	summary := list.Data.Items[0]
	require.Equal(t, requestID, summary.RequestID)
	require.Equal(t, requestPath, summary.Path)
	require.Equal(t, account.ID, summary.AccountID)
	require.Equal(t, http.StatusOK, summary.Status)
	require.True(t, summary.HasError)
	require.Positive(t, summary.ErrorCount)
	require.Equal(t, 2, summary.AttemptCount)

	detailPath := dashboardPath + "/" + summary.ID
	var result struct{ Data exceldashboard.Detail }
	require.NoError(t, json.Unmarshal(get(detailPath).Body.Bytes(), &result))
	detail := result.Data
	require.Equal(t, summary, detail.Summary)
	classified := 0
	for _, issue := range detail.Errors {
		if issue.Category == exceldashboard.ErrorCategoryUpstream || issue.Category == exceldashboard.ErrorCategoryResponseParse {
			classified++
		}
	}
	require.Equal(t, summary.ErrorCount, classified)
	require.Len(t, detail.Attempts, 2)
	require.Equal(t, "initial", detail.Attempts[0].Kind)
	require.Equal(t, "repair", detail.Attempts[1].Kind)

	assertBody := func(kind string, attempt int, metadata exceldashboard.Body, want string) {
		t.Helper()
		path := fmt.Sprintf("%s/body/%s?attempt=%d", detailPath, kind, attempt)
		require.Equal(t, exceldashboard.StateComplete, metadata.State, path)
		require.Equal(t, int64(len(want)), metadata.StoredSize, path)
		require.Equal(t, want, get(path).Body.String(), path)
	}
	assertBody(exceldashboard.ClientRequest, 0, detail.ClientRequest, clientRequest)
	assertBody(exceldashboard.ClientResponse, 0, detail.ClientResponse, client.Body.String())
	for i, attempt := range detail.Attempts {
		require.Equal(t, i+1, attempt.Number)
		require.Equal(t, http.StatusOK, attempt.Status)
		assertBody(exceldashboard.UpstreamRequest, attempt.Number, attempt.Request, string(upstreamRequests[i]))
		assertBody(exceldashboard.UpstreamResponse, attempt.Number, attempt.Response, upstreamResponses[i])
	}

	var localError *exceldashboard.Diagnostic
	for i := range detail.Errors {
		diagnostic := &detail.Errors[i]
		if diagnostic.Stage == "tool_transport" && diagnostic.CallID == originalCallID && strings.Contains(diagnostic.Message, "arguments_object_type") {
			localError = diagnostic
			break
		}
	}
	require.NotNil(t, localError, "%+v", detail.Errors)
	require.Equal(t, 1, localError.Attempt)
	require.Equal(t, "/arguments", localError.Path)
	require.JSONEq(t, string(excelJSON(t, original["arguments"])), string(localError.Input))

	prompts := make(map[int]string)
	for _, entry := range detail.Tools {
		var tool exceldashboard.Tool
		require.NoError(t, json.Unmarshal(entry, &tool))
		if tool.Prompt != "" {
			require.NotContains(t, prompts, tool.Attempt)
			prompts[tool.Attempt] = tool.Prompt
			require.Equal(t, string(ExcelToolProtocolJSON), tool.Protocol)
		}
	}
	require.Len(t, prompts, 2)
	for i, request := range upstreamRequests {
		var developerMessages []string
		for _, item := range gjson.GetBytes(request, "input").Array() {
			if item.Get("role").String() == "developer" {
				developerMessages = append(developerMessages, item.Get("content.0.text").String())
			}
		}
		require.NotEmpty(t, developerMessages)
		require.Equal(t, strings.Join(developerMessages, "\n\n"), prompts[i+1])
	}
	require.Contains(t, prompts[localError.Attempt], "Available client tools:")
	require.Contains(t, prompts[2], "Correct only transport formatting")
}

func TestExcelDashboardClassifiesUpstreamResponseErrors(t *testing.T) {
	for _, mode := range []string{"stream", "hidden"} {
		for _, outcome := range []string{"completed", "failed", "incomplete", "invalid_tool_json", "invalid_tool_schema", "read_error", "local_body_closed"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				payload := excelRepairIngressRequest("responses", true)
				payload["tools"] = []any{map[string]any{"type": "function", "name": "script", "parameters": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}, "required": []any{"code"}}}}
				output := []any{}
				if outcome == "invalid_tool_json" {
					output = []any{excelRepairTestCall(t, "bad_json", "payload", false)}
				} else if outcome == "invalid_tool_schema" {
					call := excelRepairTestWrapper(t, "bad_schema", "script", map[string]any{"code": 7})
					output = []any{call}
				}
				response := excelCompletedResponse(output)
				typ := "response.completed"
				if outcome == "failed" || outcome == "incomplete" {
					typ, response["status"] = "response."+outcome, outcome
					if outcome == "failed" {
						response["error"] = map[string]any{"code": "server_error", "message": "fixture upstream failure"}
					}
				}
				wire := excelFrame(t, map[string]any{"type": typ, "response": response})
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					_, _ = io.Copy(io.Discard, req.Body)
					var body io.Reader = strings.NewReader(wire)
					if outcome == "read_error" {
						body = &excelDashboardTerminalReadError{Reader: strings.NewReader(wire), err: io.ErrUnexpectedEOF}
					} else if outcome == "local_body_closed" {
						body = &excelDashboardTerminalReadError{Reader: strings.NewReader(""), err: http.ErrBodyReadAfterClose}
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, ContentLength: int64(len(wire)), Body: io.NopCloser(body)}, nil
				}}
				gateway := excelPublicTestService(t, transport)
				if mode == "hidden" {
					excelEnableProtocolRepair(t, gateway)
				} else {
					gateway.settingService = excelRuntimeSettings(t, "[]", "50", "error")
				}
				require.NoError(t, gateway.settingService.settingRepo.Set(t.Context(), SettingKeyOpenAIExcelToolTransport, `{"default":"json","models":{}}`))
				account := excelTestAccount()
				detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
					_, _ = gateway.forwardExcelResponses(c.Request.Context(), c, account, excelJSON(t, payload), "responses", "")
				})
				require.NotEmpty(t, detail.Attempts)
				for _, attempt := range detail.Attempts {
					require.Equal(t, 200, attempt.Status)
				}
				wantError := outcome != "completed" && outcome != "local_body_closed"
				require.Equal(t, wantError, detail.HasError, "%+v", detail.Errors)
				count := 0
				for _, issue := range detail.Errors {
					if issue.Category == exceldashboard.ErrorCategoryUpstream || issue.Category == exceldashboard.ErrorCategoryResponseParse {
						count++
					}
				}
				require.Equal(t, count, detail.ErrorCount)
				if wantError {
					require.Positive(t, count)
				}
			})
		}
	}
}

func TestExcelDashboardRepairSendAttemptAndTwoRoundPrompts(t *testing.T) {
	for _, test := range []struct {
		name   string
		failAt int
		reject bool
	}{
		{name: "first_transport_failure", failAt: 2},
		{name: "second_transport_failure", failAt: 3},
		{name: "first_rejection", failAt: 2, reject: true},
		{name: "second_rejection", failAt: 3, reject: true},
		{name: "two_round_success"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const clientInstruction = "REPAIR_CLIENT_INSTRUCTION_KEEP_SEPARATE"
			var requests [][]byte
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				requests = append(requests, body)
				number := len(requests)
				if number == test.failAt {
					if !test.reject {
						return nil, fmt.Errorf("repair transport attempt %d failed", number)
					}
					return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"repair rejected"}}`))}, nil
				}
				call := excelRepairTestCall(t, fmt.Sprintf("call_%d", number), "same operation 办公\n", number == 3)
				wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{call})})
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
			}}
			gateway := excelPublicTestService(t, transport)
			excelEnableProtocolRepair(t, gateway)
			require.NoError(t, gateway.settingService.settingRepo.Set(t.Context(), SettingKeyOpenAIExcelToolTransport, `{"default":"json","models":{}}`))
			payload := excelRepairIngressRequest("responses", false)
			payload["instructions"] = clientInstruction
			payload["prompt_cache_key"] = t.Name()
			payload["tools"] = []any{map[string]any{"type": "function", "name": "script", "parameters": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}, "required": []any{"code"}}}}
			detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
				result, err := gateway.forwardExcelResponses(c.Request.Context(), c, excelTestAccount(), excelJSON(t, payload), "responses", "")
				if test.failAt == 0 {
					require.NoError(t, err)
					require.True(t, result.StreamCompleted)
				} else {
					require.Error(t, err)
				}
			})
			wantAttempts := test.failAt
			if wantAttempts == 0 {
				wantAttempts = 3
			}
			require.Len(t, detail.Attempts, wantAttempts)
			var sendFailures []exceldashboard.Diagnostic
			for _, issue := range detail.Errors {
				if issue.Stage == "repair_send" {
					sendFailures = append(sendFailures, issue)
				}
			}
			if test.failAt > 0 {
				require.Len(t, sendFailures, 1)
				require.Equal(t, test.failAt, sendFailures[0].Attempt)
			} else {
				require.Empty(t, sendFailures)
			}
			prompts := map[int]exceldashboard.Tool{}
			for _, entry := range detail.Tools {
				var tool exceldashboard.Tool
				require.NoError(t, json.Unmarshal(entry, &tool))
				if tool.Prompt != "" {
					prompts[tool.Attempt] = tool
				}
			}
			require.Len(t, prompts, wantAttempts)
			for i, request := range requests {
				excelDashboardAssertWirePrompt(t, request, prompts[i+1], ExcelToolProtocolJSON, clientInstruction)
				if i > 0 {
					require.Equal(t, i, strings.Count(prompts[i+1].Prompt, "Correct only transport formatting"))
				}
			}
		})
	}
}

func excelDashboardAssertWirePrompt(t *testing.T, request []byte, tool exceldashboard.Tool, protocol ExcelToolProtocol, clientInstruction string) {
	t.Helper()
	var fragments []string
	var catalog string
	for _, item := range gjson.GetBytes(request, "input").Array() {
		if item.Get("role").String() != "developer" {
			continue
		}
		for _, part := range item.Get("content").Array() {
			text := part.Get("text").String()
			if text == clientInstruction {
				continue
			}
			fragments = append(fragments, text)
			if _, definitions, ok := strings.Cut(text, "Available client tools: "); ok {
				catalog = definitions
			}
		}
	}
	require.NotEmpty(t, fragments)
	require.Equal(t, strings.Join(fragments, "\n\n"), tool.Prompt)
	require.NotContains(t, tool.Prompt, clientInstruction)
	require.JSONEq(t, catalog, string(excelJSON(t, tool.Catalog)))
	definitions := gjson.Parse(catalog).Array()
	require.NotEmpty(t, definitions)
	bindings := gjson.ParseBytes(excelJSON(t, tool.Bindings))
	for _, definition := range definitions {
		require.Equal(t, string(protocol), definition.Get("transport.mode").String())
		if protocol == ExcelToolProtocolJSONRaw && definition.Get("type").String() == "function" {
			require.True(t, definition.Get("json_raw_fields").Exists())
			require.JSONEq(t, definition.Get("json_raw_binding").Raw, bindings.Get(definition.Get("name").String()).Raw)
		} else {
			require.False(t, definition.Get("json_raw_binding").Exists())
		}
	}
}

func TestExcelDashboardToolWireEvidence(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, retry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/retry=%t", protocol, retry), func(t *testing.T) {
				const clientInstruction = "CLIENT_INSTRUCTION_KEEP_SEPARATE"
				const argument = "literal \"办公\" text\n  "
				var outputWithoutCapture string
				for _, enabled := range []bool{false, true} {
					var requests [][]byte
					call := excelRepairTestCall(t, "dashboard_current_call", argument, true)
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						body, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						requests = append(requests, body)
						if retry && len(requests) == 1 {
							return &http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`))}, nil
						}
						native := excelFixtureProtocolOutput(t, req, []any{call})[0].(map[string]any)
						arguments := native["arguments"].(string)
						wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "function_call", "name": "run_officejs", "id": native["id"], "call_id": native["call_id"], "arguments": "", "status": "in_progress"}})
						fragments := []rune(arguments)
						for start := 0; start < len(fragments); start += 7 {
							wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": string(fragments[start:min(start+7, len(fragments))])})
						}
						wire += excelFixtureProtocolDoneFrames(t, native, 0)
						response := excelCompletedResponse([]any{native})
						response["created_at"] = 1700000000
						wire += excelFrame(t, map[string]any{"type": "response.completed", "response": response})
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					gateway := excelPublicTestService(t, transport)
					gateway.settingService = excelRuntimeSettings(t, "[1]", "50", "error")
					require.NoError(t, gateway.settingService.settingRepo.Set(t.Context(), SettingKeyOpenAIExcelToolTransport, fmt.Sprintf(`{"default":%q,"models":{}}`, protocol)))
					payload := excelRepairIngressRequest("responses", true)
					payload["instructions"] = clientInstruction
					payload["prompt_cache_key"] = t.Name()
					payload["tools"] = []any{map[string]any{"type": "function", "name": "script", "parameters": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}, "required": []any{"code"}}}}
					payload["input"] = []any{
						map[string]any{"type": "function_call", "name": "script", "call_id": "dashboard_history_call", "arguments": `{"code":"previous code"}`},
						map[string]any{"type": "function_call_output", "call_id": "dashboard_history_call", "output": "literal tool output 办公\n"},
						map[string]any{"type": "message", "role": "user", "content": "continue"},
					}
					body := excelJSON(t, payload)
					handle := func(c *gin.Context) {
						result, err := gateway.forwardExcelResponses(c.Request.Context(), c, excelTestAccount(), body, "responses", "")
						require.NoError(t, err)
						require.True(t, result.StreamCompleted)
					}
					if !enabled {
						c, output := excelTestContext(string(body))
						handle(c)
						outputWithoutCapture = output.Body.String()
						continue
					}
					detail, output := excelDashboardTestDetail(t, handle)
					require.Equal(t, outputWithoutCapture, output.Body.String())
					require.Contains(t, output.Body.String(), "dashboard_current_call")
					require.Contains(t, output.Body.String(), `"name":"script"`)
					require.Equal(t, 1+map[bool]int{false: 0, true: 1}[retry], len(requests))
					prompts := map[int]exceldashboard.Tool{}
					foundCall := false
					for _, entry := range detail.Tools {
						var tool exceldashboard.Tool
						require.NoError(t, json.Unmarshal(entry, &tool))
						if tool.Prompt != "" {
							prompts[tool.Attempt] = tool
						}
						if tool.CallID == "dashboard_current_call" && tool.Name == "script" && tool.Arguments != nil {
							foundCall = true
							arguments := excelJSON(t, tool.Arguments)
							if text, ok := tool.Arguments.(string); ok {
								arguments = []byte(text)
							}
							require.JSONEq(t, string(excelJSON(t, map[string]any{"code": argument})), string(arguments))
							require.Equal(t, len(requests), tool.Attempt)
						}
					}
					require.True(t, foundCall, "%s", excelJSON(t, detail.Tools))
					require.Len(t, prompts, len(requests))
					for i, request := range requests {
						excelDashboardAssertWirePrompt(t, request, prompts[i+1], protocol, clientInstruction)
						foundOutput := false
						for _, item := range gjson.GetBytes(request, "input").Array() {
							if item.Get("type").String() == "function_call_output" && item.Get("call_id").String() == "dashboard_history_call" {
								foundOutput = true
								require.Equal(t, "literal tool output 办公\n", item.Get("output").String())
							}
						}
						require.True(t, foundOutput)
					}
				}
			})
		}
	}
}
