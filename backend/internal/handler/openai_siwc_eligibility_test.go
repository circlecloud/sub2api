package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func runSIWCEligibilityHTTPHandler(t *testing.T, ctx context.Context, f siwcHandlerWSFixture, endpoint, model string, stream bool) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	key, err := f.keyService.GetByKey(ctx, wsGroupPricingKey)
	require.NoError(t, err)
	path, body := "/v1/responses", fmt.Sprintf(`{"model":%q,"input":[],"stream":%t}`, model, stream)
	if endpoint == "chat" {
		path, body = "/v1/chat/completions", fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}],"stream":%t}`, model, stream)
	}
	if endpoint == "messages" {
		path, body = "/v1/messages", fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":%t}`, model, stream)
		key.Group.AllowMessagesDispatch = true
	}
	ops := newSIWCEligibilityOps(t)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	var captured *gin.Context
	router.POST(path, func(c *gin.Context) {
		captured = c
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.User.ID, Concurrency: 1})
		c.Set(service.OpsUpstreamErrorDetailKey, "previous_private_diagnostic")
		switch endpoint {
		case "chat":
			f.h.ChatCompletions(c)
		case "messages":
			f.h.Messages(c)
		default:
			f.h.Responses(c)
		}
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	return captured, w
}

func siwcEligibilityWSClient(t *testing.T, ctx context.Context, f siwcHandlerWSFixture, ops *service.OpsService) (*coderws.Conn, <-chan *gin.Context) {
	t.Helper()
	key, err := f.keyService.GetByKey(ctx, wsGroupPricingKey)
	require.NoError(t, err)
	done := make(chan *gin.Context, 1)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.User.ID, Concurrency: 1})
		c.Next()
		done <- c
	})
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.GET("/v1/responses", f.h.ResponsesWebSocket)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.CloseNow() })
	return client, done
}

func newSIWCEligibilityOps(t *testing.T) *service.OpsService {
	t.Helper()
	resetOpsErrorLoggerStateForTest(t)
	t.Cleanup(func() { resetOpsErrorLoggerStateForTest(t) })
	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 8)
	opsErrorLogMu.Unlock()
	return service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
}

func requireSIWCEligibilitySLARows(t *testing.T, eligible bool) {
	t.Helper()
	failures := 0
	rows := 0
	for len(opsErrorLogQueue) > 0 {
		job := <-opsErrorLogQueue
		rows++
		if job.entry.StatusCode >= 400 && !job.entry.IsBusinessLimited {
			failures++
		}
		if eligible {
			encoded, err := json.Marshal(job.entry)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), "private")
		}
	}
	require.Positive(t, rows, "a denial remains visible in Ops")
	want := 1
	if eligible {
		want = 0
	}
	require.Equal(t, want, failures, "only ordinary upstream failures count towards SLA")
}

func requireSIWCEligibilityUsage(t *testing.T, ctx context.Context, f siwcHandlerWSFixture, measured bool) {
	t.Helper()
	if measured {
		select {
		case log := <-f.usage.created:
			require.Equal(t, 9, log.InputTokens)
			require.Equal(t, 3, log.OutputTokens)
		case <-ctx.Done():
			t.Fatal("measured failure usage was not recorded")
		}
		select {
		case <-f.applied:
		case <-ctx.Done():
			t.Fatal("measured failure usage was not billed")
		}
		require.Equal(t, 1, f.usage.snapshot().calls)
	} else {
		require.Zero(t, f.usage.snapshot().calls)
	}
	require.Empty(t, f.usage.created)
	require.Empty(t, f.applied)
}

func TestOpenAISiwcHandlersRequireParentTierAdmission(t *testing.T) {
	for _, test := range []struct {
		name  string
		model string
		err   error
	}{
		{name: "forged legacy model", model: "legacy-forged-model"},
		{name: "paid model on free parent", model: "paid-only-model"},
		{name: "settings unavailable", model: "gpt-5.6-luna", err: fmt.Errorf("synthetic SIWC settings failure")},
	} {
		for _, endpoint := range []string{"responses", "chat", "messages", "websocket"} {
			t.Run(endpoint+"/"+test.name, func(t *testing.T) {
				f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("unavailable model reached SIWC inference") }, siwcHandlerModelSettingsFailure{err: test.err})
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				if endpoint == "websocket" {
					client, done := siwcHandlerWSClient(t, ctx, f)
					require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(fmt.Sprintf(`{"model":%q,"input":[]}`, test.model))))
					_, event, err := client.Read(ctx)
					require.NoError(t, err)
					require.Equal(t, "failed", gjson.GetBytes(event, "response.status").String())
					require.Equal(t, "unsupported_model", gjson.GetBytes(event, "response.error.code").String())
					_, _, err = client.Read(ctx)
					require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(err))
					select {
					case <-done:
					case <-ctx.Done():
						t.Fatal("handler did not finish rejecting the request")
					}
				} else {
					_, response := runSIWCEligibilityHTTPHandler(t, ctx, f, endpoint, test.model, false)
					require.GreaterOrEqual(t, response.Code, http.StatusBadRequest, response.Body.String())
				}
				require.Zero(t, f.requests.Load())
				require.Zero(t, f.dialer.calls.Load())
				require.Empty(t, f.http.requests)
				requireSIWCEligibilityUsage(t, ctx, f, false)
			})
		}
	}
}

func TestOpenAISiwcEligibilityHTTPHandlersPreserveNeutralHealth(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat", "messages"} {
		for _, test := range []struct {
			name        string
			status      int
			errorObject string
			eligible    bool
		}{
			{"code", 403, `{"code":"subscription_sharing_user_not_eligible","param":"private_diagnostic","message":"private upstream diagnostic"}`, true},
			{"type", 403, `{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}`, true},
			{"wrapped", 502, `{"param":"private_diagnostic","message":"private wrapper diagnostic","upstream_error":{"code":"subscription_sharing_user_not_eligible","param":"private_diagnostic","message":"private upstream diagnostic"}}`, true},
			{"legacy", 403, `{"message":"User is not eligible for subscription sharing."}`, true},
			{"outer_503", 503, `{"upstream_error":{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}`, true},
			{"ordinary_403", 403, `{"code":"ordinary_denial","message":"ordinary diagnostic"}`, false},
			{"ordinary_502", 502, `{"code":"ordinary_failure","message":"ordinary diagnostic"}`, false},
			{"quota_429", 429, `{"code":"subscription_sharing_usage_limit_exceeded","message":"ordinary diagnostic"}`, false},
			{"ordinary_503", 503, `{"code":"subscription_sharing_usage_unavailable","message":"ordinary diagnostic"}`, false},
			{"ordinary_401", 401, `{"code":"subscription_sharing_invalid_user","message":"ordinary diagnostic"}`, false},
		} {
			for _, measured := range []bool{false, true} {
				if test.status == 503 && !test.eligible && !measured {
					continue // Unmetered 503 retries have their own multi-account fixture.
				}
				t.Run(fmt.Sprintf("%s/%s/measured=%t", endpoint, test.name, measured), func(t *testing.T) {
					f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("HTTP denial reached websocket") })
					f.h.cfg.Gateway.LogUpstreamErrorBody = true
					inferences := 0
					f.http.responder = func(req *http.Request, id int64) (*http.Response, error) {
						requireSIWCHandlerInferenceRequest(t, req, id)
						inferences++
						body := `{"error":` + test.errorObject
						if measured {
							body += `,"response":{"id":"resp_eligibility","usage":{"input_tokens":9,"output_tokens":3}}`
						}
						body += `}`
						return &http.Response{StatusCode: test.status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_eligibility"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
					}
					ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
					defer cancel()
					c, w := runSIWCEligibilityHTTPHandler(t, ctx, f, endpoint, "gpt-4o-mini", false)
					require.Equal(t, test.status, w.Code)
					require.Equal(t, 1, inferences, "denials and measured failures must not replay")
					require.Zero(t, f.dialer.calls.Load())
					wantHealth := 1
					if test.eligible {
						wantHealth = 0
						require.Equal(t, "subscription_sharing_user_not_eligible", gjson.GetBytes(w.Body.Bytes(), "error.code").String())
						require.Equal(t, "subscription_sharing_user_not_eligible", c.GetString(service.OpsUpstreamErrorMessageKey))
						require.Empty(t, c.GetString(service.OpsUpstreamErrorDetailKey))
						ops, _ := c.Get(service.OpsUpstreamErrorsKey)
						encoded, err := json.Marshal(ops)
						require.NoError(t, err)
						require.NotContains(t, string(encoded), "private")
						require.NotContains(t, w.Body.String(), "private")
					}
					require.Equal(t, wantHealth, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount, "neutral denials must report neither success nor failure")
					phase, businessLimited, owner, source := classifyOpsErrorLog(c, "upstream_error", gjson.GetBytes(w.Body.Bytes(), "error.message").String(), gjson.GetBytes(w.Body.Bytes(), "error.code").String(), "", test.status)
					require.Equal(t, test.eligible, businessLimited, "SLA must exclude only confirmed eligibility denials")
					if test.eligible {
						require.Equal(t, "request", phase)
						require.Equal(t, "client", owner)
						require.Equal(t, "client_request", source)
					}
					requireSIWCEligibilitySLARows(t, test.eligible)
					requireSIWCEligibilityUsage(t, ctx, f, measured)
				})
			}
		}
	}
}

func requireSIWCEligibilityHTTPWireTerminal(t *testing.T, w *httptest.ResponseRecorder, started bool) {
	t.Helper()
	if !started {
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Header().Get("Content-Type"), "application/json")
		var envelope map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope), "an unstarted stream returns one JSON response")
		require.Equal(t, "subscription_sharing_user_not_eligible", gjson.GetBytes(envelope["error"], "code").String())
		return
	}
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Header().Get("Content-Type"), "text/event-stream")
	terminals := 0
	event := ""
	var data []string
	isFailure := func(typ string) bool {
		switch typ {
		case "error", "response.error", "response.failed", "response.incomplete", "response.cancelled":
			return true
		default:
			return false
		}
	}
	for _, line := range strings.Split(w.Body.String(), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			if len(data) > 0 {
				payload := strings.Join(data, "\n")
				require.NotEqual(t, "[DONE]", payload, "an error terminal cannot complete successfully")
				require.True(t, gjson.Valid(payload), "SSE data must be a complete JSON payload")
				root := gjson.Parse(payload)
				if isFailure(event) || isFailure(root.Get("type").String()) || root.Get("error").IsObject() || root.Get("response.error").IsObject() {
					terminals++
				}
			}
			event, data = "", nil
			continue
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		} else {
			require.True(t, strings.HasPrefix(line, ":"), "SSE may contain only fields or comments")
		}
	}
	require.Empty(t, data, "every SSE frame must end with a blank line")
	require.Equal(t, 1, terminals, "the stream must contain exactly one error terminal")
}

func TestOpenAISiwcEligibilityHTTPStreamEndsWithoutReplay(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat", "messages"} {
		for _, started := range []bool{false, true} {
			for _, measured := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/started=%t/measured=%t", endpoint, started, measured), func(t *testing.T) {
					f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("HTTP stream reached websocket") })
					inferences := 0
					f.http.responder = func(req *http.Request, id int64) (*http.Response, error) {
						requireSIWCHandlerInferenceRequest(t, req, id)
						inferences++
						body := ""
						if started {
							body = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n"
						}
						body += `data: {"type":"response.failed","response":{"id":"resp_denied","status":"failed","error":{"code":"subscription_sharing_user_not_eligible","message":"private diagnostic"}`
						if measured {
							body += `,"usage":{"input_tokens":9,"output_tokens":3}`
						}
						body += "}}\n\n"
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
					}
					ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
					defer cancel()
					c, w := runSIWCEligibilityHTTPHandler(t, ctx, f, endpoint, "gpt-4o-mini", true)
					require.Contains(t, w.Body.String(), "subscription_sharing_user_not_eligible")
					require.NotContains(t, w.Body.String(), "private")
					requireSIWCEligibilityHTTPWireTerminal(t, w, started)
					require.Equal(t, 1, inferences)
					require.Zero(t, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
					streamErr, ok := service.GetOpsStreamError(c)
					require.True(t, ok)
					require.False(t, streamErr.CountTowardsSLA)
					require.True(t, streamErr.RequestScoped)
					requireSIWCEligibilitySLARows(t, true)
					requireSIWCEligibilityUsage(t, ctx, f, measured)
				})
			}
		}
	}
}

func TestOpenAISiwcEligibilityWSHandshakeHandlerKeepsHealthNeutral(t *testing.T) {
	for _, status := range []int{403, 502} {
		for _, eligible := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/eligible=%t", status, eligible), func(t *testing.T) {
				f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("rejected handshake started inference") })
				ops := newSIWCEligibilityOps(t)
				code := "ordinary_denial"
				if eligible {
					code = "subscription_sharing_user_not_eligible"
				}
				var dials atomic.Int32
				f.gateway.SetOpenAIWSClientDialer(&siwcInjectedDialer{dial: func(context.Context) (service.OpenAIWSClientConn, int, http.Header, error) {
					dials.Add(1)
					body := fmt.Sprintf(`{"error":{"code":%q,"param":"private_diagnostic","message":"private handshake diagnostic"}}`, code)
					if status == 502 && eligible {
						body = fmt.Sprintf(`{"error":{"param":"private_diagnostic","upstream_error":{"code":%q,"message":"private handshake diagnostic"}}}`, code)
					}
					return nil, status, http.Header{"X-Request-Id": {"req_handshake"}}, &service.UpstreamFailoverError{StatusCode: status, ResponseBody: []byte(body)}
				}})
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				client, done := siwcEligibilityWSClient(t, ctx, f, ops)
				require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
				_, event, err := client.Read(ctx)
				require.NoError(t, err)
				require.Equal(t, code, gjson.GetBytes(event, "response.error.code").String())
				_, _, _ = client.Read(ctx)
				var c *gin.Context
				select {
				case c = <-done:
				case <-ctx.Done():
					t.Fatal("handshake handler did not finish")
				}
				require.Equal(t, !eligible, service.OpenAISiwcWSAccountFailure(c))
				streamErr, ok := service.GetOpsStreamError(c)
				require.True(t, ok)
				require.Equal(t, !eligible, streamErr.CountTowardsSLA)
				require.Equal(t, eligible, streamErr.RequestScoped)
				requireSIWCEligibilitySLARows(t, eligible)
				wantHealth := 1
				if eligible {
					wantHealth = 0
					require.NotContains(t, string(event), "private")
					require.Equal(t, code, streamErr.Message)
				}
				require.Equal(t, wantHealth, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
				require.EqualValues(t, 1, dials.Load())
				require.Zero(t, f.requests.Load())
				requireSIWCEligibilityUsage(t, ctx, f, false)
			})
		}
	}
}

func TestOpenAISiwcEligibilityWSTurnMarkersStayScoped(t *testing.T) {
	ops := newSIWCEligibilityOps(t)
	var sent atomic.Int32
	f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
		payload := `{"type":"response.completed","response":{"id":"resp_success","status":"completed","output":[],"usage":{"input_tokens":9,"output_tokens":3}}}`
		switch sent.Add(1) {
		case 2:
			payload = `{"type":"response.failed","response":{"id":"resp_denied","status":"failed","error":{"code":"subscription_sharing_user_not_eligible","param":"private_diagnostic","message":"private diagnostic"}}}`
		case 3:
			payload = `{"type":"response.failed","response":{"id":"resp_ordinary","status":"failed","error":{"code":"ordinary_failure","message":"ordinary diagnostic"}}}`
		}
		_ = conn.Write(ctx, coderws.MessageText, []byte(payload))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client, done := siwcEligibilityWSClient(t, ctx, f, ops)
	request := []byte(`{"model":"gpt-4o-mini","input":[]}`)
	require.NoError(t, client.Write(ctx, coderws.MessageText, request))
	_, success, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(success, "type").String())
	require.NoError(t, client.Write(ctx, coderws.MessageText, request))
	_, rejection, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "subscription_sharing_user_not_eligible", gjson.GetBytes(rejection, "response.error.code").String())
	require.NotContains(t, string(rejection), "private")
	_, _, _ = client.Read(ctx)
	select {
	case c := <-done:
		markers := service.GetOpsStreamErrors(c)
		require.Len(t, markers, 1)
		require.Equal(t, 2, markers[0].Turn)
		require.True(t, markers[0].RequestScoped)
		require.False(t, markers[0].CountTowardsSLA)
		require.False(t, service.OpenAISiwcWSAccountFailure(c))
		require.False(t, service.OpenAISiwcRequestEligibilityRejected(c))
	case <-ctx.Done():
		t.Fatal("second turn did not finish")
	}
	requireSIWCEligibilitySLARows(t, true)
	requireSIWCEligibilityUsage(t, ctx, f, true)
	require.EqualValues(t, 2, f.requests.Load())
	require.EqualValues(t, 1, f.dialer.calls.Load())

	client, done = siwcEligibilityWSClient(t, ctx, f, ops)
	require.NoError(t, client.Write(ctx, coderws.MessageText, request))
	_, ordinary, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "ordinary_failure", gjson.GetBytes(ordinary, "response.error.code").String())
	_, _, _ = client.Read(ctx)
	select {
	case c := <-done:
		markers := service.GetOpsStreamErrors(c)
		require.Len(t, markers, 1)
		require.Equal(t, 1, markers[0].Turn)
		require.False(t, markers[0].RequestScoped)
		require.True(t, markers[0].CountTowardsSLA)
		require.True(t, service.OpenAISiwcWSAccountFailure(c))
		require.False(t, service.OpenAISiwcRequestEligibilityRejected(c))
	case <-ctx.Done():
		t.Fatal("ordinary connection did not finish")
	}
	requireSIWCEligibilitySLARows(t, false)
	require.Equal(t, 1, f.usage.snapshot().calls)
	require.Empty(t, f.usage.created)
	require.Empty(t, f.applied)
}

func TestOpenAISiwcEligibilityWSFramesKeepNeutralHealthAndUsage(t *testing.T) {
	for _, measured := range []bool{false, true} {
		for _, eligible := range []bool{false, true} {
			for _, wrapped := range []bool{false, true} {
				t.Run(fmt.Sprintf("measured=%t/eligible=%t/wrapped=%t", measured, eligible, wrapped), func(t *testing.T) {
					ops := newSIWCEligibilityOps(t)
					code := "ordinary_failure"
					if eligible {
						code = "subscription_sharing_user_not_eligible"
					}
					f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
						errorObject := fmt.Sprintf(`{"code":%q,"param":"private_diagnostic","message":"private diagnostic"}`, code)
						if wrapped {
							errorObject = fmt.Sprintf(`{"code":"ordinary_failure","param":"private_diagnostic","status_code":502,"upstream_error":{"code":%q,"message":"private diagnostic"}}`, code)
						}
						body := `{"type":"response.failed","response":{"id":"resp_ws_denial","status":"failed","error":` + errorObject
						if measured {
							body += `,"usage":{"input_tokens":9,"output_tokens":3}`
						}
						_ = conn.Write(ctx, coderws.MessageText, []byte(body+`}}`))
					})
					ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
					defer cancel()
					client, done := siwcEligibilityWSClient(t, ctx, f, ops)
					require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
					_, event, err := client.Read(ctx)
					require.NoError(t, err)
					require.Equal(t, code, gjson.GetBytes(event, "response.error.code").String())
					_, _, _ = client.Read(ctx)
					var c *gin.Context
					select {
					case c = <-done:
					case <-ctx.Done():
						t.Fatal("WS denial did not finish")
					}
					require.Equal(t, !eligible, service.OpenAISiwcWSAccountFailure(c))
					streamErr, ok := service.GetOpsStreamError(c)
					require.True(t, ok)
					require.Equal(t, !eligible, streamErr.CountTowardsSLA)
					require.Equal(t, eligible, streamErr.RequestScoped)
					requireSIWCEligibilitySLARows(t, eligible)
					wantHealth := 1
					if eligible {
						wantHealth = 0
						require.NotContains(t, string(event), "private")
						require.Equal(t, code, streamErr.Message)
					}
					require.Equal(t, wantHealth, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
					require.EqualValues(t, 1, f.requests.Load())
					require.EqualValues(t, 1, f.dialer.calls.Load())
					require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
					requireSIWCEligibilityUsage(t, ctx, f, measured)
				})
			}
		}
	}
}
