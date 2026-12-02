package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type excelTestHTTP struct {
	calls int
	do    func(*http.Request, string, int64, int) (*http.Response, error)
}

func (h *excelTestHTTP) Do(r *http.Request, p string, id int64, n int) (*http.Response, error) {
	if proberequest.Enabled(r.Context()) {
		if err := proberequest.Acquire(r.Context()); err != nil {
			return nil, err
		}
	}
	h.calls++
	resp, err := h.do(r, p, id, n)
	proberequest.ObserveResponse(r.Context(), resp)
	return resp, err
}
func (h *excelTestHTTP) DoWithTLS(r *http.Request, p string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return h.Do(r, p, id, n)
}
func TestExcelTestHTTPProbeBudgetScopeCancellation(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		for _, tls := range []bool{false, true} {
			t.Run(fmt.Sprintf("scoped_%t/tls_%t", scoped, tls), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var budget *proberequest.Budget
				if scoped {
					ctx, budget = proberequest.WithBudget(ctx, 1)
				}
				cancel()
				called := false
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					called = true
					require.ErrorIs(t, req.Context().Err(), context.Canceled)
					return nil, req.Context().Err()
				}}
				req := httptest.NewRequest(http.MethodGet, "https://probe.example/reference.png", nil).WithContext(ctx)
				var err error
				if tls {
					_, err = transport.DoWithTLS(req, "", 1, 1, nil)
				} else {
					_, err = transport.Do(req, "", 1, 1)
				}
				require.ErrorIs(t, err, context.Canceled)
				if scoped {
					require.False(t, called)
					require.Zero(t, transport.calls)
					require.Zero(t, budget.Used())
					require.Equal(t, 1, budget.Remaining())
				} else {
					require.True(t, called)
					require.Equal(t, 1, transport.calls)
				}
			})
		}
	}
}

func excelTestParent() *Account {
	return &Account{ID: 41, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 4, Credentials: map[string]any{"access_token": "parent-token", "chatgpt_account_id": "parent-account"}}
}
func excelTestContext(body string) (*gin.Context, *httptest.ResponseRecorder) {
	r := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(r)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	return c, r
}
func excelTestSSE(t *testing.T) *http.Response {
	t.Helper()
	output := []any{map[string]any{"id": "msg", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "OK", "annotations": []any{}}}}}
	source := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "object": "response", "status": "in_progress", "model": "gpt-5.6-sol"}}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg", "output_index": 0, "content_index": 0, "delta": "OK"}) + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(output)})
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(source))}
}

type excelRuntimeProbeRepo struct {
	AccountRepository
	parent, child *Account
	reads         []int64
}

func (r *excelRuntimeProbeRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.reads = append(r.reads, id)
	if id == r.child.ID {
		return r.child, nil
	}
	return r.parent, nil
}

func TestExcelConnectionImageModes(t *testing.T) {
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run(mode, func(t *testing.T) {
			child, parent := excelImageAccountFixture(), excelTestParent()
			repo := &excelRuntimeProbeRepo{parent: parent, child: child}
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, concurrency int) (*http.Response, error) {
				require.Equal(t, parent.ID, id)
				require.Equal(t, parent.Concurrency, concurrency)
				require.Equal(t, "https://bps.openai.com"+excelImagesEndpointPrefix+"generations", req.URL.String())
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
			}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: excelImageServiceFixture(transport), settingService: excelSettingsWithLegacyRows(t)}
			c, rec := excelTestContext("{}")
			require.NoError(t, svc.TestAccountConnection(c, child.ID, "gpt-image-2", "draw a cat", mode))
			require.Equal(t, 1, transport.calls)
			require.Contains(t, rec.Body.String(), `"success":true`)
			require.Contains(t, rec.Body.String(), excelImageTestPNGBase64)
		})
	}
}

func TestExcelConnectionImageModesUpscaleModel(t *testing.T) {
	output := upscaleWebP(t, 2, 2)
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		for _, originalMode := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/original=%t", mode, originalMode), func(t *testing.T) {
				var dispatches atomic.Int32
				dispatcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if postprocessLegacyProbe(w, r) {
						return
					}
					dispatches.Add(1)
					require.NoError(t, r.ParseMultipartForm(1<<20))
					defer r.MultipartForm.RemoveAll()
					require.Equal(t, "RealESRNet_x4plus", r.FormValue("model"))
					require.Equal(t, "medium", r.FormValue("quality"))
					require.Equal(t, "auto", r.FormValue("size"))
					file, header, err := r.FormFile("image")
					require.NoError(t, err)
					defer file.Close()
					if originalMode {
						require.Equal(t, "image/png", header.Header.Get("Content-Type"))
						data, err := io.ReadAll(file)
						require.NoError(t, err)
						require.Equal(t, excelImageTestPNGBase64, base64.StdEncoding.EncodeToString(data))
					} else {
						require.Equal(t, "image/webp", header.Header.Get("Content-Type"))
					}
					w.Header().Set("Content-Type", "image/webp")
					_, _ = w.Write(output)
				}))
				defer dispatcher.Close()
				upscale, _ := newUpscaleFixture(t, dispatcher.URL)
				child, parent := excelImageAccountFixture(), excelTestParent()
				repo := &excelRuntimeProbeRepo{parent: parent, child: child}
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, concurrency int) (*http.Response, error) {
					require.Equal(t, parent.ID, id)
					require.Equal(t, parent.Concurrency, concurrency)
					require.Equal(t, excelImagesEndpointPrefix+"generations", req.URL.Path)
					for key := range req.Header {
						require.False(t, IsOpenAIImageUpscaleHeader(key), key)
					}
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.NotContains(t, string(body), "RealESRNet_x4plus")
					require.NotContains(t, string(body), "image_upscale")
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
				}}
				gateway := excelImageServiceFixture(transport)
				gateway.SetImageUpscaleService(upscale)
				svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: gateway}
				c, rec := excelTestContext("{}")
				c.Request.Header.Set("X-Image-Upscale-Model", "invalid-inbound-model")
				opts := AccountTestOptions{ImageSize: "auto", ImageUpscale: new(true), ImageUpscaleSize: "auto", ImageUpscaleQuality: "medium", ImageUpscaleModel: "RealESRNet_x4plus", ImageUpscaleOriginal: new(originalMode)}
				require.NoError(t, svc.TestAccountConnection(c, child.ID, "gpt-image-2", "draw a cat", mode, opts))
				require.Equal(t, 1, transport.calls)
				require.EqualValues(t, 1, dispatches.Load())
				events := parseAccountTestImageModeEvents(t, rec.Body.String())
				require.Zero(t, countAccountTestImageModeEvents(events, "error"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				require.Equal(t, 2, countAccountTestImageModeEvents(events, "image"))
				var previewEvent, imageEvent TestEvent
				for _, event := range events {
					if event.Type != "image" {
						continue
					}
					switch event.ImageRole {
					case "original":
						previewEvent = event
					case "upscaled":
						imageEvent = event
					}
				}
				require.NotEmpty(t, previewEvent.ImagePairID)
				require.Equal(t, previewEvent.ImagePairID, imageEvent.ImagePairID)
				previewData, previewMIME, err := decodeAccountTestDataURL(previewEvent.ImageURL)
				require.NoError(t, err)
				require.Equal(t, "image/png", previewMIME)
				require.Equal(t, excelImageTestPNGBase64, base64.StdEncoding.EncodeToString(previewData))
				data, mime, err := decodeAccountTestDataURL(imageEvent.ImageURL)
				require.NoError(t, err)
				img, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data)})
				require.Equal(t, 2, img.Bounds().Dx())
				require.Equal(t, 2, img.Bounds().Dy())
				if originalMode {
					require.Equal(t, "image/webp", mime)
					require.Equal(t, output, data)
				} else {
					require.Equal(t, "image/png", mime)
				}
			})
		}
	}
}

func TestExcelConnectionPublicEntryIgnoresStoredSharedFlags(t *testing.T) {
	child, parent := excelTestAccount(), excelTestParent()
	child.Extra = map[string]any{"synthetic_ui_test": true}
	repo := &excelRuntimeProbeRepo{parent: parent, child: child}
	transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
		require.Equal(t, parent.ID, id)
		require.Equal(t, parent.Concurrency, concurrency)
		return excelTestSSE(t), nil
	}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
	for _, count := range []int{8, 16} {
		parent.Concurrency = count
		repo.reads = nil
		c, w := excelTestContext("{}")
		require.NoError(t, svc.TestAccountConnection(c, child.ID, "gpt-5.6-sol", "hello", "default"))
		require.Equal(t, []int64{child.ID, parent.ID}, repo.reads)
		require.NotContains(t, w.Body.String(), "Synthetic")
		require.Contains(t, w.Body.String(), `"success":true`)
	}
	require.Equal(t, 2, transport.calls)
	require.Equal(t, map[string]any{"synthetic_ui_test": true}, child.Extra)
}

func TestExcelConnectionRuntimeTracksParentOnlyUpdates(t *testing.T) {
	parent := excelTestParent()
	child := excelTestAccount()
	child.Concurrency = 99
	child.Schedulable = false
	child.GroupIDs = []int64{17}
	child.Extra = map[string]any{"stale": true}
	child.Credentials = map[string]any{"model_mapping": map[string]any{"local-alias": "gpt-5.6-sol"}, "header_override_enabled": true, "header_overrides": map[string]any{"X-Local": "own"}}
	transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
		require.Equal(t, parent.ID, id)
		require.Equal(t, parent.Concurrency, concurrency)
		require.Empty(t, proxy, "Excel with no local proxy remains direct")
		require.Equal(t, []string{"own"}, req.Header["x-local"])
		require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, "gpt-5.6-sol", excelObject(t, body)["model"])
		return excelTestSSE(t), nil
	}}
	repo := &excelTestRepo{parent: parent, route: child}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
	for _, count := range []int{8, 16} {
		parent.Concurrency = count
		parent.Proxy = &Proxy{ID: int64(count), Protocol: "http", Host: "parent.proxy", Port: 8000 + count}
		parent.ProxyID = &parent.Proxy.ID
		parent.Extra = map[string]any{"shared": count}
		c, w := excelTestContext("{}")
		require.NoError(t, svc.testOpenAIAccountConnection(c, child, "local-alias", "hello", "default"))
		require.Contains(t, w.Body.String(), `"success":true`)
		require.Equal(t, 99, child.Concurrency)
		require.False(t, child.Schedulable)
		require.Equal(t, []int64{17}, child.GroupIDs)
		require.Nil(t, child.Proxy)
		require.Equal(t, map[string]any{"stale": true}, child.Extra)
		require.NotContains(t, child.Credentials, "access_token")
	}
	require.Equal(t, 2, transport.calls)
	parent.Platform = PlatformAnthropic
	c, _ := excelTestContext("{}")
	require.Error(t, svc.testOpenAIAccountConnection(c, child, "local-alias", "hello", "default"))
	require.Equal(t, 2, transport.calls)
}

func TestExcelConnectionFreezesToolFilter(t *testing.T) {
	for _, allow := range []bool{false, true} {
		t.Run(fmt.Sprintf("allowed=%v", allow), func(t *testing.T) {
			settings := excelRuntimeSettings(t, "[]", "10", "error")
			filter := `{"mode":"whitelist","names":[]}`
			if allow {
				filter = `{"mode":"whitelist","names":["private.extra"]}`
			}
			require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolFilter, filter))
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				wire, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.NotContains(t, excelObject(t, wire), "tools")
				// A save after request construction affects the next request.
				next := `{"mode":"off","names":[]}`
				if allow {
					next = `{"mode":"whitelist","names":[]}`
				}
				require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolFilter, next))
				item := excelPolicyCall("function", "private.extra", "probe")
				source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{item})})
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
			}}
			repo := &excelTestRepo{parent: excelTestParent(), route: excelTestAccount()}
			service := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo), settingService: settings}
			c, w := excelTestContext("{}")
			err := service.testOpenAIAccountConnection(c, excelTestAccount(), "gpt-5.6-sol", "hello", "default")
			if allow {
				require.NoError(t, err, w.Body.String())
				require.Contains(t, w.Body.String(), `"success":true`)
			} else {
				require.Error(t, err)
				require.NotContains(t, w.Body.String(), `"success":true`)
			}
			require.Equal(t, 1, transport.calls)
		})
	}
}

func TestExcelConnectionUsesParentAndMeasuredTerminal(t *testing.T) {
	for _, status := range []int{200, 403, 422} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			parent := excelTestParent()
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
				require.Equal(t, int64(41), id)
				require.Equal(t, 4, n)
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				require.Equal(t, "parent-account", req.Header.Get("X-OpenAI-Account-ID"))
				require.Empty(t, req.Header.Get("X-Codex-Turn-State"))
				require.Empty(t, req.Header.Get("Originator"))
				if status == 200 {
					return excelTestSSE(t), nil
				}
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"server_error","message":"Invalid request body."}}`))}, nil
			}}
			repo := &excelTestRepo{parent: parent, route: excelTestAccount()}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo), settingService: excelSettingsWithLegacyRows(t)}
			c, w := excelTestContext("{}")
			err := svc.testOpenAIAccountConnection(c, excelTestAccount(), "gpt-5.6-sol", "hello", "default")
			require.Equal(t, 1, transport.calls)
			if status == 200 {
				require.NoError(t, err)
				require.Contains(t, w.Body.String(), `"success":true`)
			} else {
				require.Error(t, err)
				require.NotContains(t, w.Body.String(), `"success":true`)
			}
		})
	}
}

// Connection tests prefer explicit model mappings and inherit the operator's
// tier defaults when the shadow has no mapping. Empty tier defaults disable candidates.
func TestExcelConnectionDefaultModelFromOperatorMapping(t *testing.T) {
	var requested string
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		raw, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		requested = excelObject(t, raw)["model"].(string)
		return excelTestSSE(t), nil
	}}
	account := excelTestAccount()
	account.Credentials = map[string]any{"model_mapping": map[string]any{
		"zeta-alias": "gpt-7-nova",
		"my-alias":   "gpt-6-astra",
	}}
	repo := &excelTestRepo{parent: excelTestParent(), route: excelTestAccount()}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
	svc.accountRepo.(*excelTestRepo).parent.Credentials["plan_type"] = "free"
	svc.settingService = excelRuntimeSettings(t, "[]", "50", "complete_tools")
	require.NoError(t, svc.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelFreeModels, `["gpt-7-nova"]`))
	c, w := excelTestContext("{}")
	require.NoError(t, svc.testOpenAIAccountConnection(c, account, "", "hello", "default"))
	// Sorted first key, so the pick does not drift between runs.
	require.Equal(t, "gpt-6-astra", requested)
	require.Contains(t, w.Body.String(), `"success":true`)

	empty := excelTestAccount()
	empty.Credentials = map[string]any{"model_mapping": map[string]any{}}
	c, w = excelTestContext("{}")
	require.NoError(t, svc.testOpenAIAccountConnection(c, empty, "", "hello", "default"))
	require.Equal(t, "gpt-7-nova", requested)
	require.Contains(t, w.Body.String(), `"success":true`)
	require.Empty(t, empty.Credentials["model_mapping"], "inherited defaults must not be persisted on the shadow")
	require.NoError(t, svc.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelFreeModels, `[]`))
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	c, w = excelTestContext("{}")
	require.ErrorContains(t, svc.testOpenAIAccountConnection(c, empty, "", "hello", "default"), "model_mapping")
	require.NotContains(t, w.Body.String(), `"success":true`)
	require.Equal(t, 2, transport.calls)
}

func excelPublicForward(s *OpenAIGatewayService, c *gin.Context, account *Account, raw []byte, ingress string) (*OpenAIForwardResult, error) {
	if repo, ok := s.accountRepo.(*excelTestRepo); ok && repo.route == nil {
		repo.route = account
	}
	switch ingress {
	case "chat":
		c.Request.URL.Path = "/v1/chat/completions"
		return s.ForwardAsChatCompletions(c.Request.Context(), c, account, raw, "", "")
	case "messages":
		c.Request.URL.Path = "/v1/messages"
		return s.ForwardAsAnthropic(c.Request.Context(), c, account, raw, "", "")
	default:
		return s.Forward(c.Request.Context(), c, account, raw)
	}
}

func excelPublicTestService(t *testing.T, transport *excelTestHTTP) *OpenAIGatewayService {
	t.Helper()
	cfg := &config.Config{Excel: config.DefaultExcelConfig()}
	repo := &excelTestRepo{parent: excelTestParent(), route: excelTestAccount()}
	return &OpenAIGatewayService{cfg: cfg, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport, billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.6-sol": {}}}}
}

func excelPublicRequest(ingress string, stream bool) map[string]any {
	payload := map[string]any{"model": "gpt-5.6-sol", "stream": stream}
	if ingress == "responses" {
		payload["input"] = "hello"
	} else {
		payload["messages"] = []any{map[string]any{"role": "user", "content": "hello"}}
		payload["max_tokens"] = 100
	}
	return payload
}

type excelFailingHTTPWriter struct {
	*httptest.ResponseRecorder
	marker    string
	attempted string
	failed    bool
	short     bool
	cancel    context.CancelFunc
}

func (w *excelFailingHTTPWriter) Write(p []byte) (int, error) {
	w.attempted += string(p)
	if w.failed || w.marker == "" || strings.Contains(w.attempted, w.marker) {
		w.failed = true
		if w.cancel != nil {
			w.cancel()
			return w.ResponseRecorder.Write(p)
		}
		if w.short {
			return 0, nil
		}
		return 0, errors.New("fixture HTTP write failure")
	}
	return w.ResponseRecorder.Write(p)
}

func (w *excelFailingHTTPWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func TestExcelPublicHTTPDeliveryFailureRollsBackReplay(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, failure := range []string{"error", "short_write", "cancel"} {
				t.Run(ingress+map[bool]string{false: "/buffered", true: "/stream"}[stream]+"/"+failure, func(t *testing.T) {
					envelope := map[string]any{"name": "lookup", "arguments": map[string]any{"q": "delivery"}}
					native := excelNativeCall(t, envelope)
					native["call_id"] = "call_delivery_" + excelDigest(t.Name())[:24]
					scope := ""
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						body, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						outbound := excelObject(t, body)
						scope = strings.TrimPrefix(outbound["metadata"].(map[string]any)["task_id"].(string), "task_")
						wireNative := excelFixtureProtocolCall(t, req, native, envelope)
						source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{wireNative})})
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
					}}
					payload := excelPublicRequest(ingress, stream)
					tool := map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}
					if ingress == "chat" {
						tool = map[string]any{"type": "function", "function": tool}
					}
					if ingress == "messages" {
						tool = map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}
					}
					payload["tools"] = []any{tool}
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
					result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
					require.True(t, writer.failed, "fixture must fail an actual HTTP response write")
					require.Error(t, err)
					require.NotNil(t, result)
					require.False(t, result.StreamCompleted)
					require.True(t, result.ResponsesFinalUsageCaptured)
					require.Equal(t, 100, result.Usage.InputTokens)
					require.NotEmpty(t, scope)
					calls, _, decodeErr := decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON})
					require.NoError(t, decodeErr)
					for _, call := range calls {
						_, committed := excelToolReplay.get(scope, call["call_id"].(string))
						require.False(t, committed)
					}
					var failover *UpstreamFailoverError
					require.False(t, errors.As(err, &failover))
				})
			}
		}
	}
}

func TestExcelGatewayThreeIngresses(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(ingress+map[bool]string{false: "/buffered", true: "/stream"}[stream], func(t *testing.T) {
				account := excelTestAccount()
				parent := excelTestParent()
				transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
					require.Equal(t, parent.ID, id)
					require.Equal(t, parent.Concurrency, n)
					require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
					payload, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					out := excelObject(t, payload)
					require.Equal(t, true, out["stream"])
					require.Equal(t, "gpt-5.6-sol", out["model"])
					require.Empty(t, req.Header.Get("Originator"))
					return excelTestSSE(t), nil
				}}
				cfg := &config.Config{Excel: config.DefaultExcelConfig()}
				repo := &excelTestRepo{parent: parent, route: account}
				svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport, billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.6-sol": {}}}}
				payload := map[string]any{"model": "gpt-5.6-sol", "stream": stream}
				switch ingress {
				case "responses":
					payload["input"] = "hello"
				default:
					payload["messages"] = []any{map[string]any{"role": "user", "content": "hello"}}
					payload["max_tokens"] = 100
				}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(svc, c, account, raw, ingress)
				require.NoError(t, err)
				require.Equal(t, 1, transport.calls)
				require.NotNil(t, result)
				require.Equal(t, 100, result.Usage.InputTokens)
				require.Equal(t, 15, result.Usage.CacheCreationInputTokens)
				require.Equal(t, 7, result.Usage.ThinkingTokens)
				require.True(t, result.ResponsesFinalUsageCaptured)
				require.Equal(t, excelResponsesEndpoint, result.UpstreamEndpoint)
				require.Contains(t, w.Body.String(), "OK")
			})
		}
	}
}

func TestExcelPublicTerminalMatrix(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, visible := range []bool{false, true} {
				for _, tc := range []struct{ name, status, reason string }{
					{"completed", "completed", ""}, {"failed", "failed", ""},
					{"cancelled", "cancelled", ""}, {"length", "incomplete", "max_output_tokens"},
					{"unknown", "incomplete", "unknown_reason"}, {"unspecified", "incomplete", ""},
				} {
					t.Run(ingress+"/"+tc.name+map[bool]string{false: "/buffered", true: "/stream"}[stream]+map[bool]string{false: "/first", true: "/after_text"}[visible], func(t *testing.T) {
						transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
							response := excelCompletedResponse([]any{})
							response["status"] = tc.status
							if tc.reason != "" {
								response["incomplete_details"] = map[string]any{"reason": tc.reason}
							}
							if tc.status == "failed" {
								response["error"] = map[string]any{"code": "server_error", "message": "upstream failure"}
							}
							source := ""
							if visible {
								source = excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "status": "in_progress", "model": "gpt-5.6-sol"}}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "visible"})
							}
							source += excelFrame(t, map[string]any{"type": "response." + tc.status, "response": response})
							return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
						}}
						raw := excelJSON(t, excelPublicRequest(ingress, stream))
						c, w := excelTestContext(string(raw))
						result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
						accepted := tc.status == "completed" || (ingress != "responses" && tc.name == "length")
						if accepted {
							require.NoError(t, err)
						} else {
							require.Error(t, err)
						}
						var failover *UpstreamFailoverError
						require.False(t, errors.As(err, &failover))
						require.Equal(t, 1, transport.calls)
						require.NotNil(t, result)
						require.True(t, result.ResponsesFinalUsageCaptured)
						require.Equal(t, 100, result.Usage.InputTokens)
						require.Equal(t, 20, result.Usage.OutputTokens)
						require.Equal(t, "response."+tc.status, result.UpstreamTerminalEvent)
						require.Equal(t, !accepted, result.BillableFailure)
						// Measured truncations remain billable through the handler's dedicated
						// branch, but must not clear scheduler failures as completed responses.
						require.Equal(t, tc.status == "completed", result.SucceededForScheduling())
						require.Equal(t, tc.status == "completed", result.StreamCompleted)
						if ingress == "responses" {
							require.Contains(t, w.Body.String(), `"status":"`+tc.status+`"`)
						} else if !accepted {
							require.Contains(t, w.Body.String(), `"error"`)
							require.NotContains(t, w.Body.String(), `"finish_reason":"stop"`)
							require.NotContains(t, w.Body.String(), `"stop_reason":"end_turn"`)
							if !stream || !visible {
								require.Equal(t, 502, w.Code)
							} else {
								require.Equal(t, 200, w.Code)
							}
						} else if tc.name == "length" {
							if ingress == "chat" {
								require.Contains(t, w.Body.String(), `"finish_reason":"length"`)
							} else {
								require.Contains(t, w.Body.String(), `"stop_reason":"max_tokens"`)
							}
						}
					})
				}
			}
		}
	}
}

func TestExcelPublicCompatCustomRejectedBeforeUpstream(t *testing.T) {
	for _, ingress := range []string{"chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, shape := range []string{"tools", "raw_responses", "history"} {
				t.Run(ingress+"/"+shape+map[bool]string{false: "/buffered", true: "/stream"}[stream], func(t *testing.T) {
					payload := excelPublicRequest(ingress, stream)
					switch shape {
					case "tools":
						payload["tools"] = []any{map[string]any{"type": "custom", "custom": map[string]any{"name": "patch"}}}
					case "raw_responses":
						delete(payload, "messages")
						payload["input"] = "hello"
						payload["tools"] = []any{map[string]any{"type": "custom", "name": "patch"}}
					case "history":
						payload["messages"] = []any{map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "call", "type": "custom", "custom": map[string]any{"name": "patch", "input": "raw"}}}}}
					}
					transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						t.Fatal("custom compatibility request reached upstream")
						return nil, nil
					}}
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
					require.ErrorContains(t, err, "require the Responses API")
					require.Equal(t, 400, w.Code)
					require.Zero(t, transport.calls)
				})
			}
		}
	}
}

func TestExcelPublicProtocolFailureBeforeSuccess(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, issue := range []string{"missing_usage", "unknown_tool", "status_conflict", "truncation_missing_usage"} {
				if ingress == "responses" && issue == "truncation_missing_usage" {
					continue // Native Responses retains the original incomplete semantics.
				}
				t.Run(ingress+"/"+issue+map[bool]string{false: "/buffered", true: "/stream"}[stream], func(t *testing.T) {
					transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						response := excelCompletedResponse([]any{})
						eventType := "response.completed"
						switch issue {
						case "truncation_missing_usage":
							eventType = "response.incomplete"
							response["status"] = "incomplete"
							response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
							delete(response, "usage")
						case "missing_usage":
							delete(response, "usage")
						case "unknown_tool":
							response["output"] = []any{map[string]any{"type": "function_call", "name": "unknown", "id": "fc_denied", "call_id": "call_denied", "status": "completed", "arguments": `{"value":"UNKNOWN_PERMISSION_PAYLOAD"}`}}
						case "status_conflict":
							response["status"] = "cancelled"
						}
						source := excelFrame(t, map[string]any{"type": eventType, "response": response})
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
					}}
					raw := excelJSON(t, excelPublicRequest(ingress, stream))
					c, w := excelTestContext(string(raw))
					result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
					require.Error(t, err)
					require.NotNil(t, result)
					require.False(t, result.StreamCompleted)
					require.Contains(t, w.Body.String(), `"error"`)
					require.NotContains(t, w.Body.String(), `"finish_reason":"stop"`)
					require.NotContains(t, w.Body.String(), `"stop_reason":"end_turn"`)
					require.NotContains(t, w.Body.String(), "run_officejs")
					require.NotContains(t, w.Body.String(), "UNKNOWN_PERMISSION_PAYLOAD")
					if !stream {
						if ingress == "responses" && issue == "unknown_tool" {
							require.Equal(t, 200, w.Code)
							require.Contains(t, w.Body.String(), `"status":"failed"`)
							require.NotContains(t, w.Body.String(), "excel_tool_permission_denied")
							require.Contains(t, w.Body.String(), "server_error")
							requireExcelDiagnostic(t, c, "unauthorized tool output", http.StatusOK)
						} else {
							require.Equal(t, 502, w.Code)
						}
					}
					var failover *UpstreamFailoverError
					require.False(t, errors.As(err, &failover))
					require.Equal(t, 1, transport.calls)
				})
			}
		}
	}
}

func TestExcelPublicToolRoundTrips(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, custom := range []bool{false, true} {
				if custom && ingress != "responses" {
					continue
				}
				for _, arrayContent := range []bool{false, true} {
					t.Run(ingress+map[bool]string{false: "/function", true: "/custom"}[custom]+map[bool]string{false: "/buffered", true: "/stream"}[stream]+map[bool]string{false: "/text", true: "/content_array"}[arrayContent], func(t *testing.T) {
						name := "lookup"
						envelope := map[string]any{"name": name, "arguments": map[string]any{"q": "hello"}}
						if custom {
							name = "patch"
							envelope = map[string]any{"name": name, "input": "raw custom input\nwith newline"}
						}
						native := excelNativeCall(t, envelope)
						callID := t.Name()
						native["call_id"] = callID
						var sent []map[string]any
						transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
							raw, err := io.ReadAll(req.Body)
							require.NoError(t, err)
							sent = append(sent, excelObject(t, raw))
							if len(sent) == 1 {
								wireNative := excelFixtureProtocolCall(t, req, native, envelope)
								source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{wireNative})})
								return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
							}
							return excelTestSSE(t), nil
						}}
						svc := excelPublicTestService(t, transport)
						payload := excelPublicRequest(ingress, stream)
						tool := map[string]any{"type": "function", "name": name, "parameters": map[string]any{"type": "object"}}
						switch ingress {
						case "chat":
							tool = map[string]any{"type": "function", "function": map[string]any{"name": name, "parameters": map[string]any{"type": "object"}}}
						case "messages":
							tool = map[string]any{"name": name, "input_schema": map[string]any{"type": "object"}}
						default:
							if custom {
								tool = map[string]any{"type": "custom", "name": name}
							}
						}
						payload["tools"] = []any{tool}
						raw := excelJSON(t, payload)
						c, w := excelTestContext(string(raw))
						c.Set("api_key", &APIKey{ID: 12, UserID: 11})
						first, err := excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
						require.NoError(t, err)
						require.True(t, first.ResponsesFinalUsageCaptured)
						require.Contains(t, w.Body.String(), name)
						require.NotContains(t, w.Body.String(), "run_officejs")
						if custom {
							require.Contains(t, w.Body.String(), "custom_tool_call")
							require.Contains(t, w.Body.String(), "raw custom input")
						}
						switch ingress {
						case "responses":
							var content any = "hello"
							if arrayContent {
								content = []any{map[string]any{"type": "input_text", "text": "hello"}}
							}
							kind := "function_call_output"
							if custom {
								kind = "custom_tool_call_output"
							}
							payload["input"] = []any{map[string]any{"role": "user", "content": content}, map[string]any{"type": kind, "call_id": callID, "output": "result"}}
						case "chat":
							payload["messages"] = []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": callID, "type": "function", "function": map[string]any{"name": name, "arguments": `{"q":"hello"}`}}}}, map[string]any{"role": "tool", "tool_call_id": callID, "content": "result"}}
						case "messages":
							payload["messages"] = []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": callID, "name": name, "input": map[string]any{"q": "hello"}}}}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": callID, "content": "result"}}}}
						}
						raw = excelJSON(t, payload)
						// Isolation is checked through the same public replay entry, before HTTP.
						if ingress == "responses" {
							for _, boundary := range []string{"user", "key", "parent"} {
								other := excelTestAccount()
								key := &APIKey{ID: 12, UserID: 11}
								switch boundary {
								case "user":
									key.UserID = 99
								case "key":
									key.ID = 99
								case "parent":
									parent := int64(99)
									other.ParentAccountID = &parent
								}
								denied, rec := excelTestContext(string(raw))
								denied.Set("api_key", key)
								originalRepo := svc.accountRepo
								otherParent := excelTestParent()
								otherParent.ID = *other.ParentAccountID
								svc.accountRepo = &excelTestRepo{parent: otherParent, route: other}
								_, err := excelPublicForward(svc, denied, other, raw, ingress)
								svc.accountRepo = originalRepo
								require.ErrorContains(t, err, "rebuild context")
								require.Equal(t, 400, rec.Code)
								require.Equal(t, 1, transport.calls)
							}
						}
						c, w = excelTestContext(string(raw))
						c.Set("api_key", &APIKey{ID: 12, UserID: 11})
						second, err := excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
						require.NoError(t, err)
						require.True(t, second.StreamCompleted)
						require.Contains(t, w.Body.String(), "OK")
						require.Equal(t, 2, transport.calls)
						require.Equal(t, sent[0]["metadata"].(map[string]any)["task_id"], sent[1]["metadata"].(map[string]any)["task_id"])
						calls, outputs := 0, 0
						for _, item := range sent[1]["input"].([]any) {
							item := item.(map[string]any)
							if item["type"] == "function_call" {
								calls++
								require.Equal(t, callID, item["call_id"])
								require.Equal(t, "run_officejs", item["name"])
								rebuilt := excelFixtureDecodeHistory(t, item, ExcelToolProtocolRAW)
								require.Equal(t, envelope, rebuilt, "scoped and visible history preserve the requested call using the current protocol")
							}
							if item["type"] == "function_call_output" {
								outputs++
								require.Equal(t, callID, item["call_id"])
							}
						}
						require.Equal(t, 1, calls)
						require.Equal(t, 1, outputs)
					})
				}
			}
		}
	}
}

func TestExcelPublicParallelCallsRoundTrip(t *testing.T) {
	for _, tc := range []struct{ stream, explicit bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		stream := tc.stream
		t.Run(fmt.Sprintf("stream=%t/explicit=%t", stream, tc.explicit), func(t *testing.T) {
			a := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "hello"}})
			a["call_id"] = t.Name() + "_first"
			custom := excelNativeCall(t, map[string]any{"name": "patch", "input": "raw\npatch"})
			custom["id"], custom["call_id"] = "fc_patch", t.Name()+"_patch"
			b := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "single"}})
			b["id"] = "fc_second"
			b["call_id"] = t.Name() + "_single"
			text := map[string]any{"id": "msg_middle", "type": "message", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "checking"}}}
			var sent []map[string]any
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				raw, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				sent = append(sent, excelObject(t, raw))
				if len(sent) == 1 {
					source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{a, custom, text, b}))})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
				}
				return excelTestSSE(t), nil
			}}
			svc := excelPublicTestService(t, transport)
			payload := excelPublicRequest("responses", stream)
			if tc.explicit {
				payload["parallel_tool_calls"] = true
			}
			payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "required": []any{"q"}, "properties": map[string]any{"q": map[string]any{"type": "string"}}, "additionalProperties": false}}, map[string]any{"type": "custom", "name": "patch"}}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			c.Set("api_key", &APIKey{ID: 12, UserID: 11})
			first, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
			require.NoError(t, err)
			require.True(t, first.ResponsesFinalUsageCaptured)
			require.Equal(t, 100, first.Usage.InputTokens)
			require.NotContains(t, w.Body.String(), "run_officejs")
			require.Contains(t, w.Body.String(), "custom_tool_call")
			var response map[string]any
			if stream {
				for _, line := range strings.Split(w.Body.String(), "\n") {
					if strings.HasPrefix(line, "data: {") {
						event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
						if event["type"] == "response.completed" {
							response = event["response"].(map[string]any)
						}
					}
				}
			} else {
				response = excelObject(t, w.Body.Bytes())
			}
			require.NotNil(t, response)
			output := response["output"].([]any)
			require.Len(t, output, 4)
			ca, cb, cc := output[0].(map[string]any), output[1].(map[string]any), output[3].(map[string]any)
			ra := map[string]any{"type": "function_call_output", "call_id": ca["call_id"], "output": "first"}
			rb := map[string]any{"type": "custom_tool_call_output", "call_id": cb["call_id"], "output": "second"}
			rc := map[string]any{"type": "function_call_output", "call_id": cc["call_id"], "output": "single"}
			root := map[string]any{"role": "user", "content": "hello"}
			for _, bad := range []string{"missing", "conflict", "type", "user", "key", "parent"} {
				key := &APIKey{ID: 12, UserID: 11}
				account := excelTestAccount()
				input := []any{root, ca, cb, cc, rc, rb, ra}
				switch bad {
				case "missing":
					input = []any{root, rc, rb, map[string]any{"type": "function_call_output", "call_id": "missing_scoped_call", "output": "orphan"}}
				case "conflict":
					conflict := cloneExcelObject(ra)
					conflict["output"] = "conflict"
					input = append(input, conflict)
				case "type":
					wrong := cloneExcelObject(rb)
					wrong["type"] = "function_call_output"
					input[5] = wrong
				case "user":
					key.UserID = 99
					input = []any{root, rc, rb, ra} // Hidden legacy calls cannot cross tenant scope.
				case "key":
					key.ID = 99
					input = []any{root, rc, rb, ra}
				case "parent":
					parent := int64(99)
					account.ParentAccountID = &parent
					input = []any{root, rc, rb, ra}
				}
				payload["input"] = input
				badRaw := excelJSON(t, payload)
				denied, rec := excelTestContext(string(badRaw))
				denied.Set("api_key", key)
				originalRepo := svc.accountRepo
				otherParent := excelTestParent()
				otherParent.ID = *account.ParentAccountID
				svc.accountRepo = &excelTestRepo{parent: otherParent, route: account}
				_, err := excelPublicForward(svc, denied, account, badRaw, "responses")
				svc.accountRepo = originalRepo
				require.Error(t, err, bad)
				require.Equal(t, 400, rec.Code, bad)
				require.Equal(t, 1, transport.calls, bad)
			}
			payload["input"] = []any{root, ca, cb, cc, rc, rb, ra, cloneExcelObject(ra)}
			raw = excelJSON(t, payload)
			c, w = excelTestContext(string(raw))
			c.Set("api_key", &APIKey{ID: 12, UserID: 11})
			second, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
			require.NoError(t, err)
			require.True(t, second.ResponsesFinalUsageCaptured)
			require.Contains(t, w.Body.String(), "OK")
			require.Equal(t, 2, transport.calls)
			require.Equal(t, sent[0]["metadata"].(map[string]any)["task_id"], sent[1]["metadata"].(map[string]any)["task_id"])
			var calls, results []map[string]any
			for _, raw := range sent[1]["input"].([]any) {
				item := raw.(map[string]any)
				if item["type"] == "function_call" {
					calls = append(calls, item)
				}
				if item["type"] == "function_call_output" {
					results = append(results, item)
					require.NotContains(t, item, "id")
				}
			}
			require.Len(t, calls, 3)
			require.Len(t, results, 3)
			expectedEnvelopes := []any{map[string]any{"name": "lookup", "arguments": map[string]any{"q": "hello"}}, map[string]any{"name": "patch", "input": "raw\npatch"}, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "single"}}}
			for i, visible := range []map[string]any{ca, cb, cc} {
				require.Equal(t, visible["call_id"], calls[i]["call_id"])
				decoded := excelFixtureDecodeHistory(t, calls[i], ExcelToolProtocolRAW)
				require.Equal(t, expectedEnvelopes[i], decoded)
			}
			for i, expected := range []map[string]any{rc, rb, ra} {
				require.Equal(t, expected["call_id"], results[i]["call_id"])
				require.Equal(t, expected["output"], results[i]["output"])
			}
			// Complete calls remain pending without invented results, independently of cache.
			historyPrepared, err := prepareExcelTools(payload)
			require.NoError(t, err)
			pending, err := replayExcelInputPrepared([]any{ca, cb, cc}, t.Name()+"/new-process", historyPrepared, historyPrepared.catalog)
			require.NoError(t, err)
			require.Len(t, pending, 3)
			for i, visible := range []map[string]any{ca, cb, cc} {
				rebuilt := pending[i].(map[string]any)
				require.Equal(t, visible["call_id"], rebuilt["call_id"])
				decoded := excelFixtureDecodeHistory(t, rebuilt, ExcelToolProtocolRAW)
				require.Equal(t, expectedEnvelopes[i], decoded)
			}
			complete, err := replayExcelInputPrepared([]any{ca, cb, cc, rc, rb, ra}, t.Name()+"/new-process", historyPrepared, historyPrepared.catalog)
			require.NoError(t, err)
			require.Equal(t, pending, complete[:3])
			withReasoning, err := replayExcelInputPrepared([]any{ca, cb, cc, map[string]any{"type": "reasoning", "id": "rs_client", "encrypted_content": "client-encrypted-state"}}, t.Name()+"/new-process", historyPrepared, historyPrepared.catalog)
			require.NoError(t, err)
			require.Len(t, withReasoning, 4)
			require.Equal(t, pending, withReasoning[:3])
			require.Equal(t, map[string]any{"type": "reasoning", "summary": []any{}, "encrypted_content": "client-encrypted-state"}, withReasoning[3])
		})
	}
}

func TestExcelPublicParallelTextStreamsBeforeTerminal(t *testing.T) {
	for _, ending := range []string{"completed", "eof", "mixed"} {
		t.Run(ending, func(t *testing.T) {
			upstreamReader, upstreamWriter := io.Pipe()
			release := make(chan struct{})
			initial := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_live", "status": "in_progress"}}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_live", "content_index": 0, "delta": "visible before terminal"})
			text := map[string]any{"id": "msg_live", "type": "message", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "visible before terminal"}}}
			terminal := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{text})})
			var mixedOutput []any
			if ending == "mixed" {
				first := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
				first["call_id"] = t.Name() + "_first"
				second := cloneExcelObject(first)
				second["id"], second["call_id"] = "fc_second", t.Name()+"_second"
				tail := cloneExcelObject(text)
				tail["id"] = "msg_tail"
				tail["content"] = []any{map[string]any{"type": "output_text", "text": "after tools"}}
				mixedOutput = []any{text, first, second, tail}
			}
			go func() {
				defer upstreamWriter.Close()
				if _, err := io.WriteString(upstreamWriter, initial); err != nil {
					return
				}
				<-release
				if ending != "eof" {
					_, _ = io.WriteString(upstreamWriter, terminal)
				}
			}()
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if ending == "mixed" {
					output := excelFixtureProtocolOutput(t, req, mixedOutput)
					terminal = ""
					for index := 1; index < 3; index++ {
						call := output[index].(map[string]any)
						terminal += excelFrame(t, earlyParityStart(call, index)) + excelFrame(t, earlyParityDelta(call, index, call["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, call, index)
					}
					tail := output[3].(map[string]any)
					terminal += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 3, "item": tail}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 3, "item_id": "msg_tail", "content_index": 0, "delta": "after tools"}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 3, "item": tail}) + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(output)})
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: upstreamReader}, nil
			}}
			svc := excelPublicTestService(t, transport)
			forwarded := make(chan error, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					forwarded <- err
					return
				}
				c, _ := gin.CreateTestContext(w)
				c.Request = r
				c.Set("api_key", &APIKey{ID: 12, UserID: 11})
				_, err = excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
				forwarded <- err
			}))
			ctx, cancel := context.WithCancel(context.Background())
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
				cancel()
				_ = upstreamReader.Close()
				_ = upstreamWriter.Close()
				server.Close()
			}()
			payload := excelPublicRequest("responses", true)
			payload["parallel_tool_calls"] = true
			payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/responses", strings.NewReader(string(excelJSON(t, payload))))
			require.NoError(t, err)
			client := &http.Client{Timeout: 5 * time.Second}
			response, err := client.Do(req)
			require.NoError(t, err)
			defer response.Body.Close()
			frames := make(chan excelSSEFrame)
			go readExcelSSEFrames(ctx, response.Body, frames)
			deadline := time.After(2 * time.Second)
			visible := false
			for !visible {
				select {
				case frame, ok := <-frames:
					require.True(t, ok, "stream ended before immediate text")
					require.NoError(t, frame.err)
					if frame.data == "[DONE]" {
						continue
					}
					event := excelObject(t, []byte(frame.data))
					if event["type"] == "response.output_text.delta" {
						require.Equal(t, "visible before terminal", event["delta"])
						require.Equal(t, float64(0), event["output_index"])
						visible = true
					}
				case <-deadline:
					t.Fatal("parallel indexed text stalled until terminal")
				}
			}
			// The terminal is released only after the real HTTP client sees the delta.
			close(release)
			tailVisible := false
			emitted := map[string]int{}
			var final map[string]any
			for frame := range frames {
				if frame.data == "" || frame.data == "[DONE]" {
					continue
				}
				event := excelObject(t, []byte(frame.data))
				require.NotContains(t, frame.data, "run_officejs")
				if event["type"] == "response.output_text.delta" {
					require.Equal(t, "mixed", ending)
					require.Equal(t, "after tools", event["delta"])
					require.Equal(t, float64(3), event["output_index"])
					tailVisible = true
				}
				if event["type"] == "response.output_item.done" {
					item := event["item"].(map[string]any)
					emitted[item["id"].(string)] = int(event["output_index"].(float64))
				}
				if event["type"] == "response.completed" {
					final = event["response"].(map[string]any)
				}
			}
			if ending == "mixed" {
				require.True(t, tailVisible)
				require.NotNil(t, final)
				output := final["output"].([]any)
				require.Len(t, output, 4)
				require.Len(t, emitted, 3)
				for i := 1; i < len(output); i++ {
					require.Equal(t, i, emitted[output[i].(map[string]any)["id"].(string)])
				}
			}
			err = <-forwarded
			if ending != "eof" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, 1, transport.calls)
		})
	}
}

func TestExcelPublicUpstreamToolCatalogNotLeaked(t *testing.T) {
	upstreamTools := []any{map[string]any{"type": "function", "name": "run_officejs", "parameters": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string", "description": strings.Repeat("internal office automation schema ", 4000)}}}}, map[string]any{"type": "function", "name": "update_plan", "parameters": map[string]any{"type": "object"}}}
	declared := []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}}}
	for _, stream := range []bool{false, true} {
		for _, tools := range []bool{false, true} {
			t.Run(map[bool]string{false: "buffered", true: "stream"}[stream]+map[bool]string{false: "/no_tools", true: "/declared"}[tools], func(t *testing.T) {
				text := map[string]any{"id": "msg", "type": "message", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "OK"}}}
				envelope := func(status string) map[string]any {
					response := excelCompletedResponse([]any{text})
					response["status"] = status
					response["tools"] = upstreamTools
					if status != "completed" {
						delete(response, "output")
					}
					return response
				}
				source := excelFrame(t, map[string]any{"type": "response.created", "response": envelope("in_progress")}) + excelFrame(t, map[string]any{"type": "response.in_progress", "response": envelope("in_progress")}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "OK"}) + excelFrame(t, map[string]any{"type": "response.completed", "response": envelope("completed")})
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
				}}
				payload := excelPublicRequest("responses", stream)
				if tools {
					payload["tools"] = declared
				}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				c.Set("api_key", &APIKey{ID: 12, UserID: 11})
				result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
				require.NoError(t, err)
				require.True(t, result.StreamCompleted)
				rendered := w.Body.String()
				require.Contains(t, rendered, "OK")
				require.NotContains(t, rendered, "run_officejs")
				require.NotContains(t, rendered, "update_plan")
				require.NotContains(t, rendered, "internal office automation schema")
				require.Less(t, len(rendered), 16384, "upstream native catalog still inflates the response")
				envelopes := 0
				for _, frame := range strings.Split(rendered, "\n") {
					if !strings.HasPrefix(frame, "data: {") && stream {
						continue
					}
					body := strings.TrimPrefix(frame, "data: ")
					if !strings.HasPrefix(body, "{") {
						continue
					}
					event := excelObject(t, []byte(body))
					response, ok := event["response"].(map[string]any)
					if !ok {
						if event["object"] != "response" && event["status"] == nil {
							continue
						}
						response = event
					}
					envelopes++
					if !tools {
						require.Equal(t, []any{}, response["tools"])
						continue
					}
					require.Equal(t, declared, response["tools"])
				}
				require.NotZero(t, envelopes)
			})
		}
	}
}

func TestExcelPublicParallelFailureDefersCompletions(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, issue := range []string{"disabled", "schema", "empty", "duplicate", "missing_usage", "failed", "incomplete"} {
			t.Run(issue+map[bool]string{false: "/buffered", true: "/stream"}[stream], func(t *testing.T) {
				native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "ok"}})
				native["call_id"] = t.Name() + "_first"
				second := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "second"}})
				second["id"], second["call_id"] = "fc_second", t.Name()+"_second"
				output := []any{native, second}
				if issue == "duplicate" {
					output = append(output, native)
				}
				status := "completed"
				if issue == "failed" || issue == "incomplete" {
					status = issue
				}
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					currentOutput := output
					if issue == "empty" {
						invalid := cloneExcelObject(native)
						invalid["arguments"] = ""
						currentOutput = []any{invalid}
					} else {
						currentOutput = excelFixtureProtocolOutput(t, req, output)
					}
					streamed := currentOutput
					if issue == "duplicate" {
						streamed = currentOutput[:2]
					}
					source := ""
					for index, value := range streamed {
						call := value.(map[string]any)
						source += excelFrame(t, earlyParityStart(call, index)) + excelFrame(t, earlyParityDelta(call, index, call["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, call, index)
					}
					response := excelCompletedResponse(currentOutput)
					response["status"] = status
					if issue == "missing_usage" {
						delete(response, "usage")
					}
					source += excelFrame(t, map[string]any{"type": "response." + status, "response": response})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
				}}
				payload := excelPublicRequest("responses", stream)
				payload["parallel_tool_calls"] = issue != "disabled"
				qType := "string"
				if issue == "schema" {
					qType = "integer"
				}
				payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": qType}}}}}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				c.Set("api_key", &APIKey{ID: 12, UserID: 11})
				result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
				require.Error(t, err)
				require.NotNil(t, result)
				require.False(t, result.StreamCompleted)
				require.Equal(t, 1, transport.calls)
				require.NotContains(t, w.Body.String(), "run_officejs")
				if !stream {
					require.NotContains(t, w.Body.String(), `"type":"function_call"`)
					require.NotContains(t, w.Body.String(), `"type":"custom_tool_call"`)
					require.NotContains(t, w.Body.String(), "response.function_call_arguments")
				} else {
					// Identities and argument prefixes are observable; completion is
					// authorized only by a successfully validated terminal response.
					expectedDone := 0
					starts := map[string]map[string]any{}
					done := map[string]bool{}
					argumentsDone := 0
					eventCount := 0
					for _, line := range strings.Split(w.Body.String(), "\n") {
						if !strings.HasPrefix(line, "data: ") {
							continue
						}
						event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
						eventCount++
						require.NotEqual(t, "response.completed", event["type"])
						if event["type"] == "response.function_call_arguments.done" || event["type"] == "response.custom_tool_call_input.done" {
							argumentsDone++
							id, ok := event["item_id"].(string)
							require.True(t, ok)
							require.Contains(t, starts, id)
							require.Equal(t, starts[id]["output_index"], event["output_index"])
						}
						if item, ok := event["item"].(map[string]any); ok && (item["type"] == "function_call" || item["type"] == "custom_tool_call") {
							if event["type"] == "response.output_item.done" {
								id := item["id"].(string)
								require.Contains(t, starts, id)
								require.False(t, done[id])
								require.Equal(t, starts[id]["output_index"], event["output_index"])
								start := starts[id]["item"].(map[string]any)
								require.Equal(t, start["call_id"], item["call_id"])
								require.Equal(t, start["name"], item["name"])
								require.Equal(t, "completed", item["status"])
								done[id] = true
								continue
							}
							require.Equal(t, "response.output_item.added", event["type"])
							require.Equal(t, "in_progress", item["status"])
							field := "arguments"
							if item["type"] == "custom_tool_call" {
								field = "input"
							}
							require.Equal(t, "", item[field], "identity preview must start without executable arguments")
							id, ok := item["id"].(string)
							require.True(t, ok)
							require.NotEmpty(t, id)
							require.NotContains(t, starts, id)
							starts[id] = event
						}
						if event["type"] == "response.function_call_arguments.delta" || event["type"] == "response.custom_tool_call_input.delta" {
							id, ok := event["item_id"].(string)
							require.True(t, ok)
							require.Contains(t, starts, id, "argument preview must retain an announced identity")
							require.Equal(t, starts[id]["output_index"], event["output_index"])
							_, ok = event["delta"].(string)
							require.True(t, ok, "argument preview must contain text")
						}
						if terminal, ok := event["response"].(map[string]any); ok {
							if terminalOutput, exists := terminal["output"]; exists {
								items, ok := terminalOutput.([]any)
								require.True(t, ok, "response output must be an array")
								for _, value := range items {
									item, ok := value.(map[string]any)
									require.True(t, ok)
									if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
										require.True(t, done[item["id"].(string)], "failure may retain only already completed members")
									}
								}
							}
						}
					}
					require.Positive(t, eventCount, "stream rejection must produce a public event")
					require.Len(t, done, expectedDone)
					require.Equal(t, expectedDone, argumentsDone)
				}
				var failover *UpstreamFailoverError
				require.False(t, errors.As(err, &failover))
				measured := issue == "empty" || issue == "duplicate" || issue == "failed" || issue == "incomplete"
				require.Equal(t, measured, result.ResponsesFinalUsageCaptured)
				if measured {
					require.Equal(t, 100, result.Usage.InputTokens)
				} else {
					require.Zero(t, result.Usage.InputTokens)
				}
				identityCtx := context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12})
				scope, _, _, scopeErr := excelSessionScope(identityCtx, excelTestAccount(), payload, payload["input"])
				require.NoError(t, scopeErr)
				calls, _, decodeErr := decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
				if decodeErr == nil {
					for _, call := range calls {
						_, ok := excelToolReplay.get(scope, call["call_id"].(string))
						require.False(t, ok)
					}
				}
			})
		}
	}
}

// A structured-output request succeeds through every ingress with the format
// declaration removed. The declaration is not honored and never smuggled into
// the prompt, so the returned text is unconstrained; the response-header marker
// is what tells the client that promise was dropped.
func TestExcelPublicStructuredFormatDegraded(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(ingress+map[bool]string{false: "/buffered", true: "/stream"}[stream], func(t *testing.T) {
				for _, field := range []string{"response_format", "text", "output_config"} {
					var sent []byte
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						raw, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						sent = raw
						return excelTestSSE(t), nil
					}}
					payload := excelPublicRequest(ingress, stream)
					format := map[string]any{"type": "json_schema", "schema": map[string]any{"type": "object"}, "name": "structured_format_probe"}
					if field == "response_format" {
						payload[field] = format
					} else {
						payload[field] = map[string]any{"format": format}
					}
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					c.Set("api_key", &APIKey{ID: 12, UserID: 11})
					result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
					require.NoError(t, err)
					require.Equal(t, 1, transport.calls)
					require.True(t, result.ResponsesFinalUsageCaptured)
					require.NotContains(t, string(sent), "json_schema")
					require.NotContains(t, string(sent), "structured_format_probe")
					marker := w.Header().Get(excelRequestDegradedHeader)
					require.Contains(t, marker, "format")
				}
			})
		}
	}
}

// /responses/compact and the Responses WebSocket upgrade remain explicitly
// unsupported. Relaxing unsupported parameters and native Responses semantics
// does not extend to these two transports.
func TestExcelPublicCompactAndWebSocketStillRefused(t *testing.T) {
	for _, shape := range []string{"compact", "websocket"} {
		t.Run(shape, func(t *testing.T) {
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				t.Fatal("unsupported transport reached upstream")
				return nil, nil
			}}
			raw := excelJSON(t, excelPublicRequest("responses", false))
			c, w := excelTestContext(string(raw))
			if shape == "compact" {
				c.Request.URL.Path = "/v1/responses/compact"
			} else {
				c.Request.Header.Set("Upgrade", "websocket")
			}
			_, err := excelPublicTestService(t, transport).forwardExcelResponses(c.Request.Context(), c, excelTestAccount(), raw, "responses", "")
			require.ErrorContains(t, err, "websocket or responses/compact")
			require.Equal(t, 400, w.Code)
			require.Zero(t, transport.calls)
		})
	}
}

// Unsupported request parameters no longer refuse the request: they are removed
// from the forwarded body and named in the degradation response header.
func TestExcelPublicUnsupportedParametersDegraded(t *testing.T) {
	for _, field := range []string{"previous_response_id", "conversation", "background", "include"} {
		t.Run(field, func(t *testing.T) {
			var sent []byte
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				raw, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				sent = raw
				return excelTestSSE(t), nil
			}}
			payload := excelPublicRequest("responses", false)
			switch field {
			case "include":
				payload[field] = []any{"reasoning.encrypted_content"}
			case "background":
				payload[field] = true
			default:
				payload[field] = "resp_prior"
			}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			c.Set("api_key", &APIKey{ID: 12, UserID: 11})
			result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.NoError(t, err)
			require.Equal(t, 1, transport.calls)
			require.True(t, result.StreamCompleted)
			require.NotContains(t, excelObject(t, sent), field)
			require.Equal(t, field, w.Header().Get(excelRequestDegradedHeader))
		})
	}
}

// A request carrying native Responses semantics (include + reasoning.summary) on
// a model that is not covered by the chat-fallback prefix rules still runs
// through Excel, with the unsupportable fields dropped and reported.
func TestExcelPublicNativeResponsesSemanticsDegradeIntoExcel(t *testing.T) {
	account := excelTestAccount()
	account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-6-astra": "gpt-6-astra"}}
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "buffered", true: "stream"}[stream], func(t *testing.T) {
			var sent []byte
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				raw, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				sent = raw
				return excelTestSSE(t), nil
			}}
			repo := &excelTestRepo{parent: excelTestParent(), route: account}
			svc := &OpenAIGatewayService{
				cfg:              &config.Config{Excel: config.DefaultExcelConfig()},
				accountRepo:      repo,
				rateLimitService: newExcelTestRateLimiter(t, repo),
				httpUpstream:     transport,
				billingService:   &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-6-astra": {}}},
			}
			payload := map[string]any{
				"model":     "gpt-6-astra",
				"stream":    stream,
				"input":     "hello",
				"include":   []any{"reasoning.encrypted_content"},
				"reasoning": map[string]any{"effort": "high", "summary": "detailed"},
				"tools":     []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}},
			}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			c.Set("api_key", &APIKey{ID: 12, UserID: 11})
			result, err := svc.Forward(c.Request.Context(), c, account, raw)
			require.NoError(t, err)
			require.Equal(t, 1, transport.calls)
			require.True(t, result.StreamCompleted)
			require.Equal(t, "gpt-6-astra", result.UpstreamModel)
			// The real tool chain is preserved; only the native decorations go.
			require.Contains(t, string(sent), "lookup")
			require.Equal(t, "high", excelObject(t, sent)["reasoning_effort"])
			require.NotContains(t, excelObject(t, sent), "include")
			require.Equal(t, "include,reasoning.summary", w.Header().Get(excelRequestDegradedHeader))
		})
	}
}

func TestExcelGatewayPictureRetriesKeepIdentity(t *testing.T) {
	for _, tt := range []struct {
		name          string
		reject        bool
		uploadFailure bool
		prewritten    bool
		requests      int
	}{
		{name: "upload_first", requests: 1},
		{name: "cached_file", requests: 2},
		{name: "rejected_file", reject: true, requests: 1},
		{name: "upload_failure", uploadFailure: true, requests: 1},
		{name: "prewritten_control", prewritten: true, requests: 1},
	} {
		for _, stream := range []bool{false, true} {
			if tt.prewritten && !stream {
				continue
			}
			t.Run(fmt.Sprintf("%s/stream_%t", tt.name, stream), func(t *testing.T) {
				parent := excelTestParent()
				parent.Proxy = &Proxy{ID: 7, Protocol: ProxyProtocolHTTP, Host: "parent.proxy", Port: 8080}
				parent.ProxyID = &parent.Proxy.ID
				child := excelTestAccount()
				child.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolHTTP, Host: "child.proxy", Port: 9090}
				child.ProxyID = &child.Proxy.ID
				responses, uploads := 0, 0
				var taskID, turnID string
				transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
					require.Equal(t, parent.ID, id)
					require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
					require.Equal(t, child.Proxy.URL(), proxy)
					require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
					require.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
					if req.URL.Path == "/basispoints/api/attachments" {
						uploads++
						require.Zero(t, responses, "upload must precede the first Responses request")
						require.Contains(t, req.Header.Get("Content-Type"), "multipart/form-data")
						if tt.uploadFailure {
							return excelTestResponse(503, "private upstream details"), nil
						}
						return excelTestResponse(200, `{"openai_file_id":"file_excel_test"}`), nil
					}
					responses++
					require.Equal(t, 1, uploads)
					raw, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.NotContains(t, string(raw), "data:image")
					require.NotContains(t, string(raw), "image_url")
					request := excelObject(t, raw)
					metadata := request["metadata"].(map[string]any)
					if responses == 1 {
						taskID = metadata["task_id"].(string)
						turnID = metadata["turn_id"].(string)
						require.NotEmpty(t, taskID)
						require.NotEmpty(t, turnID)
					} else {
						require.Equal(t, taskID, metadata["task_id"])
						require.Equal(t, turnID, metadata["turn_id"])
					}
					var image map[string]any
					for _, item := range request["input"].([]any) {
						message := item.(map[string]any)
						if message["role"] == "user" {
							parts := message["content"].([]any)
							require.Len(t, parts, 2)
							require.Equal(t, "retain unrelated text", parts[0].(map[string]any)["text"])
							image = parts[1].(map[string]any)
						}
					}
					require.NotNil(t, image)
					if tt.uploadFailure || (tt.reject && responses > 1) {
						require.Equal(t, "input_text", image["type"])
						reason := "upstream_rejected_image"
						if tt.uploadFailure {
							reason = "upload_http_error"
						}
						require.Contains(t, image["text"], reason)
						require.NotContains(t, string(raw), "private upstream details")
					} else {
						require.Equal(t, "input_image", image["type"])
						require.Equal(t, "file_excel_test", image["file_id"])
						require.Equal(t, "high", image["detail"])
					}
					if tt.reject && responses == 1 {
						return excelTestResponse(422, `{"error":{"message":"422: Invalid request body.","type":"server_error"}}`), nil
					}
					return excelTestSSE(t), nil
				}}
				cfg := &config.Config{Excel: config.DefaultExcelConfig()}
				repo := &excelTestRepo{parent: parent, route: child}
				svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport, billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.6-sol": {}}}}
				payload := excelTestBody("message", excelTestImage(0))
				delete(payload, "metadata")
				payload["model"], payload["stream"] = "gpt-5.6-sol", stream
				raw := excelJSON(t, payload)
				for i := 0; i < tt.requests; i++ {
					c, w := excelTestContext(string(raw))
					if tt.prewritten {
						c.Header("Content-Type", "text/event-stream")
						_, err := io.WriteString(c.Writer, "event: ping\ndata: {}\n\n")
						require.NoError(t, err)
						c.Writer.Flush()
						require.True(t, c.Writer.Written())
					}
					result, err := svc.forwardExcelResponses(context.Background(), c, child, raw, "responses", "")
					require.NoError(t, err)
					require.True(t, result.ResponsesFinalUsageCaptured)
					if tt.reject || tt.uploadFailure {
						require.Equal(t, "true", w.Header().Get("X-Excel-Image-Degraded"))
					} else {
						require.Empty(t, w.Header().Get("X-Excel-Image-Degraded"))
					}
					if tt.prewritten {
						require.Contains(t, w.Body.String(), "event: ping")
					}
				}
				require.Equal(t, 1, uploads)
				wantResponses := tt.requests
				if tt.reject {
					wantResponses++
				}
				require.Equal(t, wantResponses, responses)
			})
		}
	}
}

func TestExcelGatewayNoReplayAfterVisibleFailure(t *testing.T) {
	parent := excelTestParent()
	transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
		source := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "visible"})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(source))}, nil
	}}
	cfg := &config.Config{Excel: config.DefaultExcelConfig()}
	account := excelTestAccount()
	repo := &excelTestRepo{parent: parent, route: account}
	svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport, billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.6-sol": {}}}}
	raw := []byte(`{"model":"gpt-5.6-sol","input":"hello","stream":true}`)
	c, w := excelTestContext(string(raw))
	result, err := svc.forwardExcelResponses(context.Background(), c, account, raw, "responses", "")
	require.Error(t, err)
	require.Contains(t, w.Body.String(), "visible")
	require.Equal(t, 1, transport.calls)
	require.True(t, result.UpstreamError)
	require.False(t, result.ResponsesFinalUsageCaptured)
	var failover *UpstreamFailoverError
	require.False(t, errors.As(err, &failover))
}

func TestExcelGatewayAdmittedRequestFinishesAfterSchedulingCloses(t *testing.T) {
	cfg := &config.Config{Excel: config.DefaultExcelConfig()}
	account := excelTestAccount()
	parent := excelTestParent()
	transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
		// Synchronous fixture mutation after admission: no hot reload is promised.
		// Existing scheduling switches must not invalidate an adopted stream.
		account.Schedulable = false
		parent.Schedulable = false
		return excelTestSSE(t), nil
	}}
	repo := &excelTestRepo{parent: parent, route: account}
	svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport, billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.6-sol": {}}}}
	raw := []byte(`{"model":"gpt-5.6-sol","input":"hello","stream":true}`)
	c, _ := excelTestContext(string(raw))
	result, err := svc.forwardExcelResponses(context.Background(), c, account, raw, "responses", "")
	require.NoError(t, err)
	require.True(t, result.StreamCompleted)
	require.True(t, result.ResponsesFinalUsageCaptured)
	require.Equal(t, 100, result.Usage.InputTokens)
	require.False(t, account.Schedulable)
	require.Equal(t, 1, transport.calls)
}

func excelConnectionUserMessage(t *testing.T, raw map[string]any) map[string]any {
	t.Helper()
	items, ok := raw["input"].([]any)
	require.True(t, ok, "Excel wire input must be an array")
	for _, item := range items {
		message, _ := item.(map[string]any)
		if message["role"] == "user" {
			return message
		}
	}
	t.Fatal("Excel request has no user message")
	return nil
}

func TestExcelConnectionTextAttachmentsUploadPreservesInputAndIdentity(t *testing.T) {
	const prompt = "  请结合图片和文件回答。\n保留换行。  "
	const document = "标题：测试\nsecond line\n"
	const text = prompt + "\n\n--- 说明.md ---\n" + document
	image := "data:image/png;base64," + excelTestPNG
	var firstTask, firstTurn string
	for _, fileID := range []string{"file_first_upload", "file_second_upload"} {
		t.Run(fileID, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			parent.Proxy = &Proxy{ID: 7, Protocol: ProxyProtocolHTTP, Host: "parent.proxy.invalid", Port: 8080}
			parent.ProxyID = &parent.Proxy.ID
			parent.Credentials["user_agent"] = "parent-test-agent"
			child.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolHTTP, Host: "excel.proxy.invalid", Port: 9090}
			child.ProxyID = &child.Proxy.ID
			child.Credentials = map[string]any{
				"model_mapping":           map[string]any{"text-alias": "gpt-5.6-sol"},
				"header_override_enabled": true,
				"header_overrides": map[string]any{
					"Authorization": "Bearer local-key", "ChatGPT-Account-ID": "local-account", "X-Test-Route": "excel-route",
				},
			}
			c, recorder := excelTestContext("{}")
			c.Set("api_key", &APIKey{ID: 73, UserID: 29})
			runtime, err := ComposeExcelShadowRuntimeAccount(child, parent)
			require.NoError(t, err)
			original := map[string]any{"model": "text-alias", "input": []any{map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": text},
				map[string]any{"type": "input_image", "image_url": image},
			}}}}
			expectedTask, expectedTurn, _, err := excelSessionScope(withExcelIdentity(c.Request.Context(), c), runtime, original, original["input"])
			require.NoError(t, err)
			uploads, responses := 0, 0
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
				assert.Equal(t, parent.ID, id)
				assert.Equal(t, parent.Concurrency, concurrency)
				assert.Equal(t, child.Proxy.URL(), proxy)
				assert.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
				assert.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				assert.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
				assert.Equal(t, "parent-account", req.Header.Get("X-OpenAI-Account-ID"))
				assert.Equal(t, "parent-test-agent", req.Header.Get("User-Agent"))
				assert.Equal(t, "excel-route", getHeaderRaw(req.Header, "x-test-route"))
				if req.URL.String() == excelAttachmentsURL {
					uploads++
					assert.Zero(t, responses)
					reader, err := req.MultipartReader()
					if err != nil {
						return nil, err
					}
					part, err := reader.NextPart()
					if err != nil {
						return nil, err
					}
					data, err := io.ReadAll(part)
					if err != nil {
						return nil, err
					}
					assert.Equal(t, "file", part.FormName())
					assert.True(t, strings.HasPrefix(part.FileName(), "picture-"))
					assert.True(t, strings.HasPrefix(part.Header.Get("Content-Type"), "image/"))
					assert.NotEmpty(t, data)
					return excelTestResponse(200, `{"openai_file_id":"`+fileID+`"}`), nil
				}
				responses++
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				require.Equal(t, 1, uploads)
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, int64(len(body)), req.ContentLength)
				require.NotContains(t, string(body), "data:image")
				require.NotContains(t, string(body), `"image_url"`)
				wire := excelObject(t, body)
				require.Equal(t, "gpt-5.6-sol", wire["model"])
				parts := excelConnectionUserMessage(t, wire)["content"].([]any)
				require.Len(t, parts, 2)
				require.Equal(t, map[string]any{"type": "input_text", "text": text}, parts[0])
				require.Equal(t, map[string]any{"type": "input_image", "file_id": fileID, "detail": "auto"}, parts[1])
				metadata := wire["metadata"].(map[string]any)
				require.Equal(t, "task_"+expectedTask, metadata["task_id"])
				require.Equal(t, "turn_"+expectedTurn, metadata["turn_id"])
				if firstTask == "" {
					firstTask, firstTurn = metadata["task_id"].(string), metadata["turn_id"].(string)
				} else {
					require.Equal(t, firstTask, metadata["task_id"], "a changed upload file ID must not change the task")
					require.Equal(t, firstTurn, metadata["turn_id"], "a changed upload file ID must not change the turn")
				}
				return excelTestSSE(t), nil
			}}
			repo := &excelRuntimeProbeRepo{parent: parent, child: child}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
			opts := AccountTestOptions{ImageDataURLs: []string{image}, TextFiles: []AccountTestTextFile{{Filename: "说明.md", FileData: "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(document))}}}
			require.NoError(t, svc.TestAccountConnection(c, child.ID, "text-alias", prompt, AccountTestModeDefault, opts))
			require.Equal(t, 1, uploads)
			require.Equal(t, 1, responses)
			require.Contains(t, recorder.Body.String(), `"success":true`)
			require.Equal(t, image, opts.ImageDataURLs[0])
		})
	}
}

func TestExcelConnectionTextInputDefaultsAndScope(t *testing.T) {
	for _, tt := range []struct {
		name, prompt, text string
		withFile           bool
	}{
		{name: "default", text: "Reply briefly with OK."},
		{name: "whitespace_default", prompt: " \n\t ", text: "Reply briefly with OK."},
		{name: "custom_original", prompt: "  hello\n世界  ", text: "  hello\n世界  "},
		{name: "file_default", text: "Reply briefly with OK.\n\n--- notes.txt ---\nline 1\n第二行\n", withFile: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			c, recorder := excelTestContext("{}")
			runtime, err := ComposeExcelShadowRuntimeAccount(child, parent)
			require.NoError(t, err)
			var originalInput any = tt.text
			var opts AccountTestOptions
			if tt.withFile {
				opts.TextFiles = []AccountTestTextFile{{Filename: "notes.txt", FileData: "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte("line 1\n第二行\n"))}}
				originalInput = []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": tt.text}}}}
			}
			original := map[string]any{"model": "gpt-5.6-sol", "input": originalInput}
			expectedTask, expectedTurn, _, err := excelSessionScope(withExcelIdentity(c.Request.Context(), c), runtime, original, originalInput)
			require.NoError(t, err)
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				wire := excelObject(t, body)
				content := excelConnectionUserMessage(t, wire)["content"]
				require.Equal(t, []any{map[string]any{"type": "input_text", "text": tt.text}}, content)
				metadata := wire["metadata"].(map[string]any)
				require.Equal(t, "task_"+expectedTask, metadata["task_id"])
				require.Equal(t, "turn_"+expectedTurn, metadata["turn_id"])
				return excelTestSSE(t), nil
			}}
			repo := &excelTestRepo{parent: parent, route: child}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
			require.NoError(t, svc.testExcelAccountConnection(c, child, "gpt-5.6-sol", tt.prompt, AccountTestModeDefault, opts))
			require.Equal(t, 1, transport.calls)
			require.Contains(t, recorder.Body.String(), `"success":true`)
		})
	}
}

func TestExcelConnectionTextAttachmentFailuresStopBeforeResponses(t *testing.T) {
	for _, tt := range []struct {
		name, reason string
		uploadStatus int
		uploadError  bool
		uploads      int
		images       int
		configure    func(*config.ExcelConfig)
	}{
		{name: "upload_http_failure", reason: "upload_http_error", uploadStatus: 503, uploads: 1, images: 1},
		{name: "upload_invalid_response", reason: "upload_invalid_response", uploadStatus: 200, uploads: 1, images: 1},
		{name: "upload_transport_failure", reason: "upload_transport_error", uploadError: true, uploads: 1, images: 1},
		{name: "uploads_disabled", reason: "attachment_upload_disabled", images: 1, configure: func(cfg *config.ExcelConfig) { cfg.AttachmentUploadEnabled = false }},
		{name: "image_budget_degraded", reason: "image_byte_limit", images: 1, configure: func(cfg *config.ExcelConfig) { cfg.MaxImageBytes = 1 }},
		{name: "image_count_degraded", reason: "image_count_limit", uploadStatus: 201, uploads: 1, images: 2, configure: func(cfg *config.ExcelConfig) { cfg.MaxImagesPerRequest = 1 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Excel: config.DefaultExcelConfig()}
			if tt.configure != nil {
				tt.configure(&cfg.Excel)
			}
			uploads, responses := 0, 0
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if req.URL.String() != excelAttachmentsURL {
					responses++
					return excelTestSSE(t), nil
				}
				uploads++
				if tt.uploadError {
					return nil, errors.New("private upload token and payload")
				}
				if tt.uploadStatus == 201 {
					return excelTestResponse(201, `{"openai_file_id":"file_before_count_limit"}`), nil
				}
				return excelTestResponse(tt.uploadStatus, `{"error":"private upload token and payload"}`), nil
			}}
			repo := &excelTestRepo{parent: excelTestParent(), route: excelTestAccount()}
			svc := &AccountTestService{cfg: cfg, accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
			opts := AccountTestOptions{TextFiles: []AccountTestTextFile{{Filename: "notes.txt", FileData: "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte("private attachment body"))}}}
			for i := 0; i < tt.images; i++ {
				opts.ImageDataURLs = append(opts.ImageDataURLs, "data:image/png;base64,"+excelTestPNG)
			}
			c, recorder := excelTestContext("{}")
			err := svc.testExcelAccountConnection(c, excelTestAccount(), "gpt-5.6-sol", "keep the attachment", AccountTestModeDefault, opts)
			require.ErrorContains(t, err, tt.reason)
			require.Equal(t, tt.uploads, uploads)
			require.Zero(t, responses, "an omitted picture must not become a successful text-only probe")
			require.NotContains(t, recorder.Body.String(), `"success":true`)
			require.NotContains(t, recorder.Body.String(), "private upload token and payload")
			require.NotContains(t, recorder.Body.String(), "private attachment body")
			require.NotContains(t, recorder.Body.String(), excelTestPNG)
		})
	}
}

func TestExcelConnectionTextTransportErrorRedactsAttachmentEcho(t *testing.T) {
	const document = "private-document-fragment-that-must-not-escape\n第二行"
	image := "data:image/png;base64," + excelTestPNG
	for _, attached := range []bool{false, true} {
		t.Run(fmt.Sprintf("attachments=%t", attached), func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			repo := &excelRuntimeProbeRepo{parent: parent, child: child}
			uploads, responses := 0, 0
			message := "mock dial connection refused"
			if attached {
				message = "request prefix: " + document[:25] + " " + image[:50]
			}
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if req.URL.String() == excelAttachmentsURL {
					uploads++
					return excelTestResponse(200, `{"openai_file_id":"file_before_transport_error"}`), nil
				}
				responses++
				return nil, errors.New(message)
			}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
			var opts AccountTestOptions
			if attached {
				opts.ImageDataURLs = []string{image}
				opts.TextFiles = []AccountTestTextFile{{Filename: "private.txt", FileData: "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(document))}}
			}
			c, recorder := excelTestContext("{}")
			err := svc.TestAccountConnection(c, child.ID, "gpt-5.6-sol", "inspect attached context", AccountTestModeDefault, opts)
			require.Error(t, err)
			require.Equal(t, 1, responses)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_start"))
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
			if attached {
				require.Equal(t, 1, uploads)
				require.Equal(t, "request_failed", firstAccountTestImageModeEvent(events, "error").Code)
				for _, sensitive := range []string{document[:25], image[:50], "private.txt", "base64"} {
					require.NotContains(t, err.Error(), sensitive)
					require.NotContains(t, recorder.Body.String(), sensitive)
				}
			} else {
				require.Zero(t, uploads)
				require.ErrorContains(t, err, message)
				require.Contains(t, recorder.Body.String(), message)
			}
		})
	}
}

func TestExcelGatewayRequiresConfiguredPricing(t *testing.T) {
	repo := &excelTestRepo{parent: excelTestParent(), route: excelTestAccount()}
	svc := &OpenAIGatewayService{cfg: &config.Config{Excel: config.DefaultExcelConfig()}, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
	raw := []byte(`{"model":"gpt-5.6-sol","input":"hello"}`)
	c, w := excelTestContext(string(raw))
	_, err := svc.forwardExcelResponses(context.Background(), c, excelTestAccount(), raw, "responses", "")
	require.Error(t, err)
	require.Equal(t, 503, w.Code)
	require.Contains(t, err.Error(), "no configured pricing")
}
