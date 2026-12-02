package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExcelDashboardGzipBodyBudgetMatchesBusinessRequest(t *testing.T) {
	for _, input := range []string{
		`{"model":"excel","input":"hello","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"query":{"type":"string"}}}}]}`,
		"{\"model\":\"excel\",\"input\":\"hello\x01\",\"tools\":[{\"type\":\"function\",\"name\":\"lookup\",\"parameters\":{\"type\":\"object\"}}]}",
	} {
		var wire bytes.Buffer
		zip := gzip.NewWriter(&wire)
		_, err := io.WriteString(zip, input)
		require.NoError(t, err)
		require.NoError(t, zip.Close())
		store, err := exceldashboard.Open(t.TempDir())
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		run := func(limit int64, capture bool) *httptest.ResponseRecorder {
			router := gin.New()
			handlers := []gin.HandlerFunc{RequestBodyLimit(1<<20, httputil.NewBodyMemoryBudget(limit))}
			if capture {
				handlers = append(handlers, store.Middleware(exceldashboard.CaptureText|exceldashboard.CaptureImage))
			}
			handlers = append(handlers, GatewayJSONBodyGuard(1<<20, 1<<20, func(context.Context, int64) bool { return true }), func(c *gin.Context) {
				exceldashboard.Start(c.Request.Context(), 1, "excel")
				body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
				require.NoError(t, err)
				c.Data(http.StatusOK, "application/json", body)
			})
			router.POST("/responses", handlers...)
			req := httptest.NewRequest(http.MethodPost, "/responses", bytes.NewReader(wire.Bytes()))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", "gzip")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			return response
		}
		// The exact baseline includes the validator's own allocation policy. Find
		// its smallest successful budget, then use that same business budget with
		// the dashboard attached.
		low, high := int64(0), int64(1<<20)
		for low+1 < high {
			mid := (low + high) / 2
			if run(mid, false).Code == http.StatusOK {
				high = mid
			} else {
				low = mid
			}
		}
		baseline := run(high, false)
		require.Equal(t, http.StatusOK, baseline.Code)
		observed := run(high, true)
		t.Logf("wire=%d decoded=%d business_budget=%d baseline=%d capture=%d", wire.Len(), len(input), high, baseline.Code, observed.Code)
		require.Equal(t, baseline.Code, observed.Code, "capture must not change admission of a valid gzip tool request")
		require.Equal(t, baseline.Body.String(), observed.Body.String())
	}
}

func TestExcelDashboardMetadataUsesValidatedClientBody(t *testing.T) {
	for _, tc := range []struct {
		name, route, body, model string
		stream                   *bool
	}{
		{name: "OpenAI default", route: "/responses", body: `{"model":"client-default"}`, model: "client-default", stream: new(bool)},
		{name: "OpenAI true", route: "/v1/chat/completions", body: `{"model":"chat","stream":true}`, model: "chat", stream: func() *bool { b := true; return &b }()},
		{name: "OpenAI false", route: "/backend-api/codex/responses", body: `{"model":"codex","stream":false}`, model: "codex", stream: new(bool)},
		{name: "OpenAI wrong type", route: "/responses", body: `{"model":"client","stream":"true"}`, model: "client"},
		{name: "OpenAI null", route: "/responses", body: `{"model":"client","stream":null}`, model: "client"},
		{name: "other protocol", route: "/messages", body: `{"model":"claude","stream":true}`, model: "claude"},
		{name: "other protocol default", route: "/v1/messages", body: `{"model":"claude"}`, model: "claude"},
		{name: "Live nested model", route: "/v1/live", body: `{"session":{"model":"live-client"},"model":"ignored","stream":true}`, model: "live-client"},
		{name: "normalized", route: "/responses", body: "\xef\xbb\xbf{\"model\":\"normalized\",\"input\":\"\x01\"}", model: "normalized", stream: new(bool)},
		{name: "malformed", route: "/responses", body: `{"model":`, model: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			router := gin.New()
			router.POST(tc.route, store.Middleware(exceldashboard.CaptureText|exceldashboard.CaptureImage), func(c *gin.Context) {
				if tc.name == "malformed" {
					exceldashboard.StartPreRoutingFailure(c.Request.Context(), exceldashboard.CaptureText)
				}
			}, GatewayJSONBodyGuard(1<<20, 1<<20, func(context.Context, int64) bool { return true }), func(c *gin.Context) {
				// The model snapshot must survive activation and later upstream
				// rewriting of the already-read request body.
				exceldashboard.Start(c.Request.Context(), 1, "excel")
				c.Request.Body = httputil.NewPrereadBody([]byte(`{"model":"rewritten-upstream"}`))
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodPost, tc.route, bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(httptest.NewRecorder(), req)
			page, err := store.List(t.Context(), false, "", 1, 20)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			item := page.Items[0]
			if tc.model == "" {
				require.Nil(t, item.Model)
			} else {
				require.Equal(t, tc.model, *item.Model)
			}
			require.Equal(t, tc.stream, item.Stream)
		})
	}
}

func TestExcelDashboardIngressFailureRespectsCaptureKind(t *testing.T) {
	const (
		malformedImage  = `{"model":"gpt-image-2","prompt":`
		malformedForced = `{"model":"gpt-6.1-sol","tool_choice":{"type":"image_generation"},"input":`
		forcedImage     = `{"model":"gpt-6.1-sol","tool_choice":{"type":"image_generation"},"model":"another-text-model"}`
		textWithImage   = `{"model":"gpt-6.1-sol","input":[{"type":"input_image","image_url":"https://example.test/ref.png"}],"model":"another-text-model"}`
		optionalImage   = `{"model":"gpt-6.1-sol","tools":[{"type":"image_generation"}],"model":"another-text-model"}`
	)
	for _, tc := range []struct {
		name, path, body string
		kind             exceldashboard.CaptureKind
		wantCapture      bool
	}{
		{"malformed image endpoint", "/v1/images/generations", malformedImage, exceldashboard.CaptureImage, true},
		{"disabled image endpoint", "/v1/images/edits/async", malformedImage, exceldashboard.CaptureText, false},
		{"malformed image model", "/v1/responses", malformedImage, exceldashboard.CaptureImage, true},
		{"malformed forced tool", "/v1/responses", malformedForced, exceldashboard.CaptureImage, true},
		{"forced tool", "/v1/responses", forcedImage, exceldashboard.CaptureImage, true},
		{"disabled forced tool", "/v1/responses", forcedImage, exceldashboard.CaptureText, false},
		{"text with attachment", "/v1/responses", textWithImage, exceldashboard.CaptureText, true},
		{"attachment does not activate image capture", "/v1/responses", textWithImage, exceldashboard.CaptureImage, false},
		{"optional tool", "/v1/responses", optionalImage, exceldashboard.CaptureText, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			lookups := 0
			router := gin.New()
			router.POST(tc.path, func(c *gin.Context) {
				c.Set(string(ContextKeyAPIKey), &service.APIKey{Group: &service.Group{ID: 17, Platform: service.PlatformOpenAI}})
			}, store.Middleware(tc.kind), GatewayJSONBodyGuard(4096, 4096, func(context.Context, int64) bool {
				lookups++
				return true
			}), RejectConflictingRequestFields(), func(*gin.Context) {
				t.Fatal("invalid request reached the gateway handler")
			})
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			page, err := store.List(t.Context(), false, "", 1, 10)
			require.NoError(t, err)
			if tc.wantCapture {
				require.Equal(t, 1, lookups)
				require.Equal(t, 1, page.Total)
				require.Equal(t, "pre_routing_failure", page.Items[0].Attribution)
			} else {
				require.Zero(t, lookups)
				require.Zero(t, page.Total)
			}
		})
	}
}

func TestExcelDashboardGatewayIngressBodies(t *testing.T) {
	var compressed bytes.Buffer
	zip := gzip.NewWriter(&compressed)
	_, err := zip.Write([]byte(`{"model":`))
	require.NoError(t, err)
	require.NoError(t, zip.Close())

	for _, test := range []struct {
		name, encoding, attribution string
		body, adapted               []byte
		candidate, authenticate     bool
		selectExcel                 bool
		wantCalls, wantStatus       int
	}{
		{"selected", "", "excel", []byte("\xef\xbb\xbf{ \"model\": \"m\", \"input\": \"\x01\" }\n"), []byte("{ \"model\": \"m\", \"input\": \"\\u0001\" }\n"), true, true, true, 0, 200},
		{"compressed malformed", "gzip", "pre_routing_failure", compressed.Bytes(), nil, true, true, false, 1, 400},
		{"conflicting fields", "", "pre_routing_failure", []byte(`{"model":"m","model":"n"}`), nil, true, true, false, 1, 400},
		{"another upstream", "", "", []byte(`{"model":"m"}`), []byte(`{"model":"m"}`), true, true, false, 0, 200},
		{"no Excel candidate", "", "", []byte(`{"model":`), nil, false, true, false, 1, 400},
		{"no authenticated key", "", "", []byte(`{"model":`), nil, true, false, false, 0, 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			calls := 0
			candidate := func(_ context.Context, groupID int64) bool {
				calls++
				require.EqualValues(t, 17, groupID)
				return test.candidate
			}
			router := gin.New()
			router.POST("/responses", RequestBodyLimit(4096), func(c *gin.Context) {
				if test.authenticate {
					c.Set(string(ContextKeyAPIKey), &service.APIKey{Group: &service.Group{ID: 17, Platform: service.PlatformOpenAI}})
				}
			}, store.Middleware(exceldashboard.CaptureText|exceldashboard.CaptureImage), GatewayJSONBodyGuard(4096, 4096, candidate), RejectConflictingRequestFields(), func(c *gin.Context) {
				body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
				require.NoError(t, err)
				require.Equal(t, test.adapted, body)
				if test.selectExcel {
					exceldashboard.Start(c.Request.Context(), 51, "shadow")
				}
				c.Data(http.StatusOK, "application/json", []byte("{ \"ok\": true }\n"))
			})
			req := httptest.NewRequest(http.MethodPost, "/responses", bytes.NewReader(test.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", test.encoding)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, req)
			require.Equal(t, test.wantStatus, recorder.Code)
			require.Equal(t, test.wantCalls, calls)

			page, err := store.List(t.Context(), false, "", 1, 10)
			require.NoError(t, err)
			if test.attribution == "" {
				require.Empty(t, page.Items)
				return
			}
			require.Len(t, page.Items, 1)
			entry := page.Items[0]
			require.Equal(t, test.attribution, entry.Attribution)
			if test.attribution == "pre_routing_failure" {
				require.Zero(t, entry.AccountID)
				detail, err := store.Detail(t.Context(), entry.ID)
				require.NoError(t, err)
				require.Len(t, detail.Errors, 1)
				diagnostic := detail.Errors[0]
				require.Equal(t, "ingress.parse", diagnostic.Stage)
				if test.encoding != "" {
					require.Contains(t, diagnostic.Message, "EOF")
					require.Positive(t, diagnostic.Offset)
				} else {
					require.Equal(t, "model", diagnostic.Path)
				}
			}
			for kind, want := range map[string][]byte{exceldashboard.ClientRequest: test.body, exceldashboard.ClientResponse: recorder.Body.Bytes()} {
				meta, body, err := store.OpenBody(t.Context(), entry.ID, kind, 0)
				require.NoError(t, err)
				got, err := io.ReadAll(body)
				require.NoError(t, err)
				require.NoError(t, body.Close())
				require.Equal(t, want, got)
				if kind == exceldashboard.ClientRequest {
					require.Equal(t, test.encoding, meta.ContentEncoding)
				}
			}
		})
	}
}
