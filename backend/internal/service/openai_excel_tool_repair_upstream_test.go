package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelRepairPolicyRepo struct {
	excelHTTPSharedPolicyRepo
	parent *Account
	route  *Account
}

func (r *excelRepairPolicyRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	for _, account := range []*Account{r.parent, r.route} {
		if account != nil && account.ID == id {
			return account, nil
		}
	}
	return nil, ErrAccountNotFound
}

type excelRepairReleaseBody struct {
	io.Reader
	once    sync.Once
	release func()
}

func (b *excelRepairReleaseBody) Close() error { b.once.Do(b.release); return nil }

type excelRepairObservedWriter struct {
	gin.ResponseWriter
	writes chan string
}

func (w *excelRepairObservedWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.writes <- string(p[:n])
	}
	return n, err
}
func (w *excelRepairObservedWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func excelRepairIngressRequest(ingress string, stream bool) map[string]any {
	payload := excelPublicRequest(ingress, stream)
	if ingress == "chat" {
		payload["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
	} else if ingress == "messages" {
		payload["tools"] = []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
	} else {
		payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
	}
	return payload
}

func excelEnableProtocolRepair(t *testing.T, s *OpenAIGatewayService) {
	t.Helper()
	s.settingService = excelRuntimeSettings(t, "[]", "50", "error")
	require.NoError(t, s.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelProtocolRepairEnabled, "true"))
}

func excelRepairMixedOutput(t *testing.T) []any {
	t.Helper()
	native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "accepted"}})
	native["call_id"] = "accepted_" + excelDigest(t.Name())[:20]
	return []any{
		map[string]any{"type": "message", "id": "accepted_message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "ACCEPTED_TEXT"}, map[string]any{"type": "refusal", "refusal": "ACCEPTED_REFUSAL"}}},
		map[string]any{"type": "reasoning", "id": "accepted_reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": "ACCEPTED_THINKING"}}, "encrypted_content": "opaque_signature"},
		native,
	}
}

func TestExcelProtocolRepairSixIngressModesWaitForTerminal(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", ingress, stream), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					output := excelRepairMixedOutput(t)
					prefix := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "model": "gpt-5.6-sol", "status": "in_progress", "output": []any{}}})
					message := output[0].(map[string]any)
					prefix += excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "item_id": message["id"], "delta": "ACCEPTED_TEXT"})
					prefix += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": message})
					consumed, release := make(chan struct{}), make(chan struct{})
					var releaseOnce sync.Once
					releaseTerminal := func() { releaseOnce.Do(func() { close(release) }) }
					defer releaseTerminal()
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						response := excelCompletedResponse(excelFixtureProtocolOutput(t, req, output))
						r, w := io.Pipe()
						go func() {
							defer w.Close()
							if _, err := io.WriteString(w, prefix); err != nil {
								return
							}
							close(consumed)
							select {
							case <-release:
							case <-req.Context().Done():
								return
							}
							_, _ = io.WriteString(w, excelFrame(t, map[string]any{"type": "response.completed", "response": response}))
						}()
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: r}, nil
					}}
					s := excelPublicTestService(t, transport)
					excelEnableProtocolRepair(t, s)
					s.cfg.Gateway.StreamDataIntervalTimeout = 1
					payload := excelRepairIngressRequest(ingress, stream)
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					ctx, cancel := context.WithCancel(c.Request.Context())
					defer cancel()
					c.Request = c.Request.WithContext(WithOpenAIStreamFirstTokenRectifier(ctx, 1, 1, 2*time.Second, time.Millisecond))
					observed := &excelRepairObservedWriter{ResponseWriter: c.Writer, writes: make(chan string, 1024)}
					c.Writer = observed
					type outcome struct {
						result *OpenAIForwardResult
						err    error
					}
					done := make(chan outcome, 1)
					finished := make(chan struct{})
					go func() {
						defer close(finished)
						result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
						done <- outcome{result, err}
					}()
					defer func() {
						cancel()
						releaseTerminal()
						<-finished
					}()
					select {
					case <-consumed:
					case <-time.After(2 * time.Second):
						t.Fatal("upstream draft was not read")
					}
					if stream {
						select {
						case chunk := <-observed.writes:
							require.NotContains(t, chunk, "ACCEPTED_")
							require.NotContains(t, chunk, "response.created")
							require.NotContains(t, chunk, "message_start")
							if ingress == "messages" {
								require.Contains(t, chunk, "ping")
							} else {
								require.Contains(t, chunk, ":")
							}
						case result := <-done:
							t.Fatalf("buffered stream ended before terminal: %v", result.err)
						case <-time.After(2 * time.Second):
							t.Fatal("missing hidden-read heartbeat")
						}
					} else {
						select {
						case chunk := <-observed.writes:
							t.Fatalf("non-streaming body was written before terminal: %s", chunk)
						case result := <-done:
							t.Fatalf("request ended before terminal: %v", result.err)
						case <-time.After(20 * time.Millisecond):
						}
					}
					releaseTerminal()
					var result outcome
					select {
					case result = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("buffered request did not finish")
					}
					require.NoError(t, result.err, w.Body.String())
					require.True(t, result.result.StreamCompleted)
					require.Equal(t, 1, transport.calls)
					require.Contains(t, w.Body.String(), "ACCEPTED_TEXT")
					if ingress == "messages" {
						require.Equal(t, 1, strings.Count(w.Body.String(), "ACCEPTED_REFUSAL"))
					}
					if stream {
						require.NotNil(t, result.result.FirstTokenMs)
						require.GreaterOrEqual(t, *result.result.FirstTokenMs, 400)
					}
				})
			})
		}
	}
}

func TestExcelProtocolRepairUnknownSixIngressModes(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", ingress, stream), func(t *testing.T) {
				unknown := excelNativeCall(t, map[string]any{"name": "not_in_catalog", "arguments": map[string]any{}})
				unknown["call_id"] = "rejected_" + excelDigest(t.Name())[:20]
				draft := map[string]any{"type": "message", "id": "rejected_message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "PRIVATE_REJECTED_DRAFT"}}}
				accepted := excelRepairMixedOutput(t)
				var requests []map[string]any
				var authorizations []string
				var active atomic.Bool
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, parent int64, concurrency int) (*http.Response, error) {
					require.Equal(t, excelTestParent().ID, parent)
					require.Equal(t, 1, concurrency)
					require.True(t, active.CompareAndSwap(false, true), "original body must release the single parent slot before correction")
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					requests = append(requests, excelObject(t, body))
					authorizations = append(authorizations, req.Header.Get("Authorization"))
					output := []any{draft, unknown}
					if len(requests) == 2 {
						output = accepted
					}
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, output))})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: &excelRepairReleaseBody{Reader: strings.NewReader(wire), release: func() { active.Store(false) }}}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.accountRepo.(*excelTestRepo).parent.Concurrency = 1
				excelEnableProtocolRepair(t, s)
				payload := excelRepairIngressRequest(ingress, stream)
				payload["prompt_cache_key"] = t.Name()
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.True(t, result.StreamCompleted)
				require.Equal(t, 2, transport.calls)
				require.Equal(t, 200, result.Usage.InputTokens)
				require.Equal(t, 40, result.Usage.OutputTokens)
				usageService := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
				usageService.accountRepo = &excelResourceAccountRepo{parent: excelTestParent(), route: excelTestAccount()}
				ledger := &openAIRecordUsageDedupBillingRepoStub{}
				usageService.usageBillingRepo = ledger
				recorded, recordErr := usageService.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{APIKey: &APIKey{ID: 12}, User: &User{ID: 11}, Account: excelTestAccount(), OriginalModel: result.Model, UpstreamEndpoint: result.UpstreamEndpoint, RequestPayloadHash: t.Name(), Result: result})
				require.NoError(t, recordErr)
				require.True(t, recorded.Billing.Applied)
				require.Len(t, ledger.fingerprints, 1)
				require.Equal(t, 40, recorded.UsageLog.OutputTokens)
				require.Equal(t, authorizations[0], authorizations[1])
				require.Equal(t, requests[0]["model"], requests[1]["model"])
				for _, key := range []string{"task_id", "turn_id"} {
					require.Equal(t, requests[0]["metadata"].(map[string]any)[key], requests[1]["metadata"].(map[string]any)[key])
				}
				scope := strings.TrimPrefix(requests[0]["metadata"].(map[string]any)["task_id"].(string), "task_")
				_, committed := excelToolReplay.get(scope, accepted[2].(map[string]any)["call_id"].(string))
				require.True(t, committed)
				_, rejected := excelToolReplay.get(scope, unknown["call_id"].(string))
				require.False(t, rejected)
				require.NotContains(t, w.Body.String(), "PRIVATE_REJECTED_DRAFT")
				require.NotContains(t, w.Body.String(), "not_in_catalog")
				require.Contains(t, w.Body.String(), "ACCEPTED_TEXT")
				if ingress == "messages" {
					require.Equal(t, 1, strings.Count(w.Body.String(), "ACCEPTED_REFUSAL"))
				}
			})
		}
	}
}

func TestExcelProtocolRepairBufferedVisibleReasoning(t *testing.T) {
	for _, ingress := range []string{"chat", "messages"} {
		for _, summary := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/summary=%t", ingress, summary), func(t *testing.T) {
				reasoning := map[string]any{"type": "reasoning", "id": "visible_reasoning", "content": []any{map[string]any{"type": "reasoning_text", "text": "VISIBLE_REASONING"}}, "encrypted_content": "opaque_signature"}
				if summary {
					reasoning["summary"] = []any{map[string]any{"type": "summary_text", "text": "VISIBLE_SUMMARY"}}
				}
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{reasoning})})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				excelEnableProtocolRepair(t, s)
				payload := excelPublicRequest(ingress, false)
				payload["messages"] = []any{map[string]any{"role": "user", "content": "reasoning view " + t.Name()}}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.True(t, result.StreamCompleted)
				require.Equal(t, 1, strings.Count(w.Body.String(), "VISIBLE_REASONING"))
				if summary {
					require.Equal(t, 1, strings.Count(w.Body.String(), "VISIBLE_SUMMARY"))
				}
			})
		}
	}
}

func TestExcelProtocolRepairCorrectionHTTPAuthPolicyOnce(t *testing.T) {
	for _, status := range []int{401, 403} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%t", status, stream), func(t *testing.T) {
				unknown := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
				draft := map[string]any{"type": "message", "id": "auth_draft", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "PRIVATE_AUTH_DRAFT"}}}
				calls := 0
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					calls++
					if calls == 2 {
						return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": []string{"60"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"token_revoked","message":"PRIVATE_AUTH_FAILURE"}}`))}, nil
					}
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{draft, unknown}))})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				excelEnableProtocolRepair(t, s)
				repo := &excelRepairPolicyRepo{parent: excelTestParent(), route: excelTestAccount()}
				s.accountRepo = repo
				s.rateLimitService.accountRepo = repo
				raw := excelJSON(t, excelRepairIngressRequest("responses", stream))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
				require.Error(t, err)
				require.NotNil(t, result)
				require.True(t, result.BillableFailure)
				require.Equal(t, 100, result.Usage.InputTokens)
				require.Equal(t, 2, calls)
				require.Equal(t, []int64{excelTestParent().ID}, repo.errorIDs)
				require.NotContains(t, w.Body.String(), "PRIVATE_AUTH_")
				require.NotContains(t, w.Body.String(), "response.created")
				if stream {
					require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
				}
			})
		}
	}
}

func TestExcelProtocolRepairCorrectionHTTPQuotaPolicyOnce(t *testing.T) {
	unknown := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
	calls := 0
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		calls++
		if calls == 2 {
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"60"}, "X-Request-Id": []string{"correction_429"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"usage_limit_reached","resets_in_seconds":60}}`))}, nil
		}
		wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{unknown}))})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
	}}
	s := excelPublicTestService(t, transport)
	excelEnableProtocolRepair(t, s)
	raw := excelJSON(t, excelRepairIngressRequest("responses", false))
	c, _ := excelTestContext(string(raw))
	result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
	require.Error(t, err)
	require.NotNil(t, result)
	require.True(t, result.BillableFailure)
	require.Equal(t, 100, result.Usage.InputTokens)
	require.Equal(t, 2, calls)
	require.Equal(t, "60", result.UpstreamHeaders.Get("Retry-After"))
	repo := s.accountRepo.(*excelTestRepo)
	require.Equal(t, []int64{repo.route.ID}, repo.rateLimited)
	require.NotNil(t, repo.route.RateLimitResetAt)
	require.Nil(t, repo.parent.RateLimitResetAt)
}

func TestExcelProtocolRepairCorrectionHTTPWaitKeepsAlive(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				unknown := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
				release, entered := make(chan struct{}), make(chan struct{})
				var releaseOnce sync.Once
				releaseCorrection := func() { releaseOnce.Do(func() { close(release) }) }
				defer releaseCorrection()
				attempts := 0
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					attempts++
					output := []any{unknown}
					if attempts == 2 {
						close(entered)
						select {
						case <-release:
						case <-req.Context().Done():
							return nil, req.Context().Err()
						}
						output = []any{}
					}
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, output))})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				excelEnableProtocolRepair(t, s)
				s.cfg.Gateway.StreamDataIntervalTimeout = 1
				payload := excelRepairIngressRequest(ingress, true)
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				ctx, cancel := context.WithCancel(c.Request.Context())
				defer cancel()
				c.Request = c.Request.WithContext(ctx)
				observed := &excelRepairObservedWriter{ResponseWriter: c.Writer, writes: make(chan string, 1024)}
				c.Writer = observed
				type outcome struct {
					result *OpenAIForwardResult
					err    error
				}
				done := make(chan outcome, 1)
				finished := make(chan struct{})
				go func() {
					defer close(finished)
					result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
					done <- outcome{result, err}
				}()
				defer func() {
					cancel()
					releaseCorrection()
					<-finished
				}()
				select {
				case <-entered:
				case <-time.After(2 * time.Second):
					t.Fatal("correction HTTP callback was not reached")
				}
				select {
				case chunk := <-observed.writes:
					require.NotContains(t, chunk, "response.created")
					require.NotContains(t, chunk, "message_start")
					require.NotContains(t, chunk, "unknown")
					if ingress == "messages" {
						require.Contains(t, chunk, "ping")
					} else {
						require.Contains(t, chunk, ":")
					}
				case result := <-done:
					t.Fatalf("request ended while correction HTTP was waiting: %v", result.err)
				case <-time.After(2 * time.Second):
					t.Fatal("correction HTTP wait suppressed heartbeat")
				}
				releaseCorrection()
				select {
				case result := <-done:
					require.NoError(t, result.err, w.Body.String())
					require.True(t, result.result.StreamCompleted)
					require.Equal(t, 200, result.result.Usage.InputTokens)
				case <-time.After(2 * time.Second):
					t.Fatal("correction HTTP did not complete")
				}
			})
		})
	}
}

func TestExcelProtocolRepairCorrectionGuardFailureKeepsOriginalUsage(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", ingress, stream), func(t *testing.T) {
				unknown := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
				attempts := 0
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					attempts++
					response := excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{unknown}))
					if attempts == 2 {
						response["model"] = "blocked-model"
						response["output"] = []any{}
					}
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService, _ = excelModelRouterSettings(t, true, "gpt-5.6-sol")
				require.NoError(t, s.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelProtocolRepairEnabled, "true"))
				s.accountRepo = &modelRouterCooldownRepo{AccountRepository: s.accountRepo}
				payload := excelRepairIngressRequest(ingress, stream)
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.False(t, IsModelRouterBlocked(err))
				require.NotNil(t, result)
				require.True(t, result.BillableFailure)
				require.Equal(t, 100, result.Usage.InputTokens)
				require.Equal(t, 20, result.Usage.OutputTokens)
				require.Equal(t, 2, attempts)
				require.NotContains(t, w.Body.String(), "blocked-model")
			})
		}
	}
}

func TestExcelProtocolRepairHTTPDeliveryRollbackSixModes(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, failure := range []string{"error", "short_write", "cancel"} {
				t.Run(fmt.Sprintf("%s/%t/%s", ingress, stream, failure), func(t *testing.T) {
					native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "delivered"}})
					native["call_id"] = "buffered_delivery_" + excelDigest(t.Name())[:20]
					scope := ""
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						body, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						scope = strings.TrimPrefix(excelObject(t, body)["metadata"].(map[string]any)["task_id"].(string), "task_")
						wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{native}))})
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					s := excelPublicTestService(t, transport)
					excelEnableProtocolRepair(t, s)
					payload := excelRepairIngressRequest(ingress, stream)
					raw := excelJSON(t, payload)
					writer := &excelFailingHTTPWriter{ResponseRecorder: httptest.NewRecorder(), short: failure == "short_write"}
					if stream {
						writer.marker = map[string]string{"responses": "response.completed", "chat": `"finish_reason":"tool_calls"`, "messages": "message_stop"}[ingress]
					}
					c, _ := gin.CreateTestContext(writer)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(raw)))
					if failure == "cancel" {
						ctx, cancel := context.WithCancel(c.Request.Context())
						defer cancel()
						writer.cancel = cancel
						c.Request = c.Request.WithContext(ctx)
					}
					c.Set("api_key", &APIKey{ID: 12, UserID: 11})
					result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
					require.True(t, writer.failed)
					require.Error(t, err)
					require.NotNil(t, result)
					require.False(t, result.StreamCompleted)
					require.Equal(t, 100, result.Usage.InputTokens)
					_, cached := excelToolReplay.get(scope, native["call_id"].(string))
					require.False(t, cached)
				})
			}
		}
	}
}

func TestExcelProtocolRepairCorrectionHTTPFailureKeepsOriginalUsage(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			calls := 0
			unknown := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				calls++
				if calls == 2 {
					return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"PRIVATE_FAILURE"}}`))}, nil
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{unknown}))})))}, nil
			}}
			s := excelPublicTestService(t, transport)
			excelEnableProtocolRepair(t, s)
			payload := excelRepairIngressRequest(ingress, false)
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
			require.Error(t, err)
			require.NotNil(t, result)
			require.True(t, result.BillableFailure)
			require.Equal(t, 100, result.Usage.InputTokens)
			require.Equal(t, 20, result.Usage.OutputTokens)
			require.False(t, IsModelRouterBlocked(err))
			require.Equal(t, 2, calls)
			require.NotContains(t, w.Body.String(), "PRIVATE_FAILURE")
		})
	}
}
