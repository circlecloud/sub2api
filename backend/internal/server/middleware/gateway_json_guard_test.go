package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/jsonvalidation"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayRequestFieldValidationOwnsOnlyFieldDiagnostics(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/messages", "/v1beta/models/gemini:generateContent"} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			body := []byte(`{"metadata":{"role":"user","Role":"system"}}`)
			c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			err := ValidateGatewayRequestFields(c, body)
			var fieldErr *GatewayRequestFieldConflictError
			require.ErrorAs(t, err, &fieldErr)
			require.Equal(t, "metadata.Role", fieldErr.Field)
			require.False(t, c.IsAborted())
			require.False(t, c.Writer.Written())
			require.Empty(t, recorder.Body.String())
			reason, marked := GetIngressRejectReason(c)
			require.True(t, marked)
			require.Equal(t, IngressRejectConflictingRequestFields, reason)
			AbortWithGatewayJSONError(c, err)
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Contains(t, recorder.Body.String(), "metadata.Role")
			if strings.HasPrefix(path, "/v1beta/") {
				require.Contains(t, recorder.Body.String(), `"status":"INVALID_ARGUMENT"`)
			} else {
				require.Contains(t, recorder.Body.String(), `"type":"invalid_request_error"`)
			}
		})
	}
}

func TestGatewayJSONGuardRejectsBeforeSideEffects(t *testing.T) {
	cases := []struct{ name, body string }{
		{"model", `{"model":"a","model":"b"}`},
		{"same", `{"model":"a","model":"a"}`},
		{"escaped", `{"model":"a","m\u006fdel":"b"}`},
		{"stream", `{"stream":true,"stream":false}`},
		{"messages", `{"messages":[],"messages":[]}`},
		{"nested", `{"metadata":{"a":1,"a":2}}`},
		{"thinking", `{"thinking":{"type":"enabled","type":"disabled"}}`},
		{"array", `{"messages":[{"role":"user","role":"system"}]}`},
		{"truncated", `{"model":"a"`},
		{"trailing", `{"model":"a"} {}`},
		{"depth", strings.Repeat("[", jsonvalidation.MaxDepth+1) + "0" + strings.Repeat("]", jsonvalidation.MaxDepth+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var modelReads, accountSelections, upstreamCalls, usageWrites int
			router := gin.New()
			router.POST("/v1/responses", RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 1<<10), RejectConflictingRequestFields(), func(c *gin.Context) {
				modelReads++
				accountSelections++
				upstreamCalls++
				usageWrites++
				c.Status(http.StatusNoContent)
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "text/plain")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			require.Equal(t, []int{0, 0, 0, 0}, []int{modelReads, accountSelections, upstreamCalls, usageWrites})
		})
	}
}

func TestGatewayJSONGuardPreservesUpstreamAdmissionOrderAndLimits(t *testing.T) {
	duplicate := `{"model":"allowed","model":"other","input":[]}`
	for _, tc := range []struct {
		name       string
		body       string
		blockModel bool
		budget     int64
		status     int
		reads      int
		reason     IngressRejectReason
	}{
		{"conflict", duplicate, false, 16 << 20, 400, 1, IngressRejectConflictingRequestFields},
		{"allowlist", duplicate, true, 16 << 20, 404, 1, IngressRejectModelNotAllowed},
		{"case_variant", `{"model":"allowed","Model":"other"}`, false, 16 << 20, 400, 1, IngressRejectConflictingRequestFields},
		{"invalid_suffix", `{"model":"allowed","model":"other","tail":`, true, 16 << 20, 400, 0, ""},
		{"deep_suffix", `{"model":"allowed","model":"other","tail":` + strings.Repeat("[", jsonvalidation.MaxDepth) + "0" + strings.Repeat("]", jsonvalidation.MaxDepth) + `}`, true, 16 << 20, 400, 0, ""},
		{"budget_suffix", `{"model":"allowed","model":"other","tail":[` + strings.Repeat("0,", 512) + `0]}`, true, 80 << 10, 503, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := httputil.NewBodyMemoryBudget(tc.budget)
			reads := 0
			var rejection IngressRejectReason
			router := gin.New()
			router.POST("/v1/responses", RequestBodyLimit(1<<20, budget), func(c *gin.Context) {
				models := []string{"allowed", "other"}
				if tc.blockModel {
					models = []string{"allowed"}
				}
				c.Set(string(ContextKeyAPIKey), &service.APIKey{Group: &service.Group{
					Platform:       service.PlatformOpenAI,
					ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: models},
				}})
				c.Next()
				rejection, _ = GetIngressRejectReason(c)
			}, GatewayJSONBodyGuard(1<<20, 1<<10), func(c *gin.Context) {
				reads++
				body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
				require.NoError(t, err)
				require.Equal(t, tc.body, string(body))
				requestmodel.ResetRequestBody(c.Request, body)
				c.Next()
			}, GroupModelAllowlist(), RejectConflictingRequestFields(), func(c *gin.Context) {
				t.Fatal("rejected JSON reached upstream dispatch")
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Equal(t, tc.reads, reads)
			require.Equal(t, tc.reason, rejection)
			if tc.reason == IngressRejectConflictingRequestFields {
				require.Contains(t, rec.Body.String(), "more than once")
			}
			ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer release()
			require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, tc.budget))
		})
	}
}

func TestGatewayJSONGuardCachesSyntaxWhileUpstreamOwnsFieldConflicts(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	body := []byte(`{"model":"a","model":"a"}`)
	require.NoError(t, validateGatewayJSONBytes(c, body, "lenient"))
	ctx, release := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), httputil.NewBodyMemoryBudget(1))
	defer release()
	c.Request = c.Request.WithContext(ctx)
	require.NoError(t, validateGatewayJSONBytes(c, body, "lenient"), "syntax cache remains valid for identical bytes")
	field, conflict := requestmodel.ConflictingField("application/json", body)
	require.True(t, conflict)
	require.Equal(t, "model", field)
	body[10] = 'b'
	require.ErrorIs(t, validateGatewayJSONBytes(c, body, "lenient"), httputil.ErrRequestBodyMemoryBudget)
}

func TestGatewayJSONGuardPreservesBodyAndMetadata(t *testing.T) {
	body := ` {"model":"gpt-5","n":1234567890123456789012345678901234567890,"a":{"id":1},"b":{"id":2},"text":"{\"model\":1,\"model\":2}"} `
	for _, compressed := range []bool{false, true} {
		t.Run(map[bool]string{false: "identity", true: "gzip"}[compressed], func(t *testing.T) {
			var wire bytes.Buffer
			if compressed {
				writer := gzip.NewWriter(&wire)
				_, err := writer.Write([]byte(body))
				require.NoError(t, err)
				require.NoError(t, writer.Close())
			} else {
				wire.WriteString(body)
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", &wire)
			req.Header.Set("Content-Length", "client-length")
			originalLength := req.ContentLength
			if compressed {
				req.Header.Set("Content-Encoding", "gzip")
			}
			router := gin.New()
			router.POST("/v1/responses", RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 1<<10), func(c *gin.Context) {
				got, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
				require.NoError(t, err)
				require.Equal(t, body, string(got))
				if compressed {
					require.Empty(t, c.GetHeader("Content-Encoding"))
					require.Empty(t, c.GetHeader("Content-Length"))
					require.Equal(t, int64(len(body)), c.Request.ContentLength)
				} else {
					require.Equal(t, "client-length", c.GetHeader("Content-Length"))
					require.Equal(t, originalLength, c.Request.ContentLength)
				}
				c.Status(http.StatusNoContent)
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		})
	}
}

func TestGatewayJSONGuardLenientAndStrictContracts(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		status     int
		expected   string
	}{
		{"/v1/responses", "\xef\xbb\xbf{\"input\":\"a\nb\"}", 204, `{"input":"a\u000ab"}`},
		{"/v1/responses", "\xef\xbb\xbf{\"input\":\"a\nb\",\"input\":\"b\"}", 400, ""},
		{"/v1/embeddings", "\xef\xbb\xbf{\"input\":\"a\nb\"}", 400, ""},
		{"/v1/search", "{\"query\":\"a\nb\"}", 400, ""},
		{"/v1/responses", "", 204, ""},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			router := gin.New()
			router.POST(tc.path, RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 1<<10), RejectConflictingRequestFields(), func(c *gin.Context) {
				got, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, tc.expected, string(got))
				c.Status(204)
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
		})
	}
}

func TestGatewayJSONGuardValidationCacheTracksBytesAndPolicy(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	body := []byte(`{"a":1,"b":2}`)
	require.NoError(t, validateGatewayJSONBytes(c, body, "lenient"))
	for i := 0; i < 12; i++ {
		require.NoError(t, validateGatewayJSONBytes(c, []byte(`{"revision":`+strconv.Itoa(i)+`}`), "lenient"))
	}
	ctx, release := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), httputil.NewBodyMemoryBudget(1))
	defer release()
	c.Request = c.Request.WithContext(ctx)
	requestmodel.ResetRequestBody(c.Request, body)
	// A successful cache hit cannot afford another scanner reservation.
	require.NoError(t, validateGatewayJSONBytes(c, body, "lenient"))
	require.ErrorIs(t, validateGatewayJSONBytes(c, body, "strict"), httputil.ErrRequestBodyMemoryBudget)
	body[8] = 'a'
	require.ErrorIs(t, validateGatewayJSONBytes(c, body, "lenient"), httputil.ErrRequestBodyMemoryBudget)
	c.Request = c.Request.WithContext(context.Background())
	require.NoError(t, validateGatewayJSONBytes(c, body, "lenient"))
	field, conflict := requestmodel.ConflictingField("application/json", body)
	require.True(t, conflict)
	require.Equal(t, "a", field)
}

func TestGatewayJSONGuardCacheTracksMultipartContract(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Request.Header.Set("Content-Type", "audio/wav")
	body := []byte("RIFF\x00\xffaudio")
	require.NoError(t, validateGatewayJSONBytes(c, body, "voice"))
	c.Request.Header.Set("Content-Type", "application/json")
	require.ErrorIs(t, validateGatewayJSONBytes(c, body, "voice"), jsonvalidation.ErrInvalidJSON)
}

func TestGatewayJSONGuardTextLimitPrecedesReaders(t *testing.T) {
	for _, path := range []string{"/v1/embeddings", "/v1/alpha/search", "/v1/systemone", "/alpha/search", "/backend-api/codex/alpha/search"} {
		t.Run(path, func(t *testing.T) {
			router := gin.New()
			called := false
			router.POST(path, RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 32), func(c *gin.Context) { called = true; c.Status(204) })
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"input":"`+strings.Repeat("a", 100)+`"}`)))
			require.Equal(t, 413, rec.Code, rec.Body.String())
			require.False(t, called)
		})
	}
}

func TestGatewayJSONGuardBodyLimitKeepsProtocolAndBudgetClassification(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/messages", "/v1/systemone"} {
		for _, resource := range []bool{false, true} {
			name := path + "/size"
			body := `{"input":"` + strings.Repeat("a", 1024) + `"}`
			budgetBytes := int64(1 << 20)
			if resource {
				name = path + "/budget"
				body = `{"input":"ok"}`
				budgetBytes = 1
			}
			t.Run(name, func(t *testing.T) {
				budget := httputil.NewBodyMemoryBudget(budgetBytes)
				router := gin.New()
				called := false
				router.POST(path, RequestBodyLimit(256, budget), GatewayJSONBodyGuard(256, 256), func(c *gin.Context) { called = true; c.Status(204) })
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
				require.False(t, called)
				if resource {
					require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
					require.Equal(t, "1", rec.Header().Get("Retry-After"))
					require.Contains(t, rec.Body.String(), "buffering capacity is exhausted")
					require.NotContains(t, rec.Body.String(), "limit is")
				} else {
					require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
					require.Contains(t, rec.Body.String(), "limit is 256B")
					require.Contains(t, rec.Body.String(), `"type":"invalid_request_error"`)
				}
				if path == "/v1/messages" {
					require.Contains(t, rec.Body.String(), `"type":"error"`)
				} else {
					require.NotContains(t, rec.Body.String(), `"type":"error"`)
				}
				ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
				defer release()
				require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, budgetBytes))
			})
		}
	}
}

func TestGatewayJSONGuardResourceErrorsAndCleanup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget int64
		body   io.Reader
		cancel bool
		status int
	}{
		{"validator_budget", 1024, strings.NewReader(`{"model":"a"}`), false, 503},
		{"body_budget", 1, strings.NewReader(`{"model":"a"}`), false, 503},
		{"cancelled", 1 << 20, strings.NewReader(`{"model":"a"}`), true, 499},
		{"timeout", 1 << 20, gatewayJSONReadError{err: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}}, false, 408},
		{"io_error", 1 << 20, gatewayJSONReadError{err: io.ErrUnexpectedEOF}, false, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := httputil.NewBodyMemoryBudget(tc.budget)
			router := gin.New()
			called := false
			router.POST("/v1/responses", RequestBodyLimit(1<<20, budget), GatewayJSONBodyGuard(1<<20, 100), func(c *gin.Context) { called = true; c.Status(204) })
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", tc.body)
			if tc.cancel {
				ctx, cancel := context.WithCancel(req.Context())
				cancel()
				req = req.WithContext(ctx)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.False(t, called)
			ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer release()
			require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, tc.budget))
		})
	}
}

type gatewayJSONReadError struct{ err error }

func (r gatewayJSONReadError) Read([]byte) (int, error) { return 0, r.err }

func TestGatewayJSONGuardLiveSessionBudgetFailuresReleaseReservations(t *testing.T) {
	for _, capacity := range []int64{512, 4096} {
		t.Run(strconv.FormatInt(capacity, 10), func(t *testing.T) {
			var wire bytes.Buffer
			writer := multipart.NewWriter(&wire)
			require.NoError(t, writer.WriteField("sdp", "v=0"))
			require.NoError(t, writer.WriteField("session", `{"model":"gpt-live"}`))
			require.NoError(t, writer.Close())
			budget := httputil.NewBodyMemoryBudget(capacity)
			called := false
			router := gin.New()
			router.POST("/v1/live", RequestBodyLimit(1<<20, budget), GatewayJSONBodyGuard(1<<20, 100), func(c *gin.Context) { called = true; c.Status(204) })
			req := httptest.NewRequest(http.MethodPost, "/v1/live", &wire)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, 503, rec.Code, rec.Body.String())
			require.False(t, called)
			ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer release()
			require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, capacity))
		})
	}
}

func TestGatewayJSONGuardChecksAllMultipartSessionSyntax(t *testing.T) {
	for _, suffix := range []string{`{"model":"other"}`, `{"model":`} {
		var wire bytes.Buffer
		writer := multipart.NewWriter(&wire)
		require.NoError(t, writer.WriteField("session", `{"model":"a","model":"b"}`))
		require.NoError(t, writer.WriteField("session", suffix))
		require.NoError(t, writer.Close())
		body := bytes.Clone(wire.Bytes())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/live", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		ctx, release := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), httputil.NewBodyMemoryBudget(1<<20))
		c.Request = c.Request.WithContext(ctx)
		var want error
		if suffix == `{"model":` {
			want = jsonvalidation.ErrInvalidJSON
		}
		require.ErrorIs(t, validateGatewayJSONBytes(c, body, "live"), want)
		if want == nil {
			field, conflict := requestmodel.ConflictingField(writer.FormDataContentType(), body)
			require.True(t, conflict)
			require.Equal(t, "session.model", field)
		}
		require.Equal(t, body, wire.Bytes())
		require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, 1<<20))
		release()
	}
}

func TestGatewayJSONGuardLiveMultipartOnlyChecksSession(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(map[bool]string{true: "valid", false: "invalid_session"}[valid], func(t *testing.T) {
			var wire bytes.Buffer
			writer := multipart.NewWriter(&wire)
			require.NoError(t, writer.WriteField("sdp", "v=0\r\n{not json model model}"))
			file, err := writer.CreateFormFile("session", "session.json")
			require.NoError(t, err)
			_, err = file.Write([]byte(`{"model":1,"model":2}`))
			require.NoError(t, err)
			session := `{"model":"gpt-live","instructions":"ok"}`
			if !valid {
				session = `{"model":"gpt-live","model":`
			}
			require.NoError(t, writer.WriteField("session", session))
			require.NoError(t, writer.Close())
			original := append([]byte(nil), wire.Bytes()...)
			called := false
			router := gin.New()
			router.POST("/v1/live", RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 100), func(c *gin.Context) {
				called = true
				got, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, original, got)
				require.NoError(t, ValidateLiveRequestJSON(c))
				c.Status(204)
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/live", bytes.NewReader(original))
			req.Header.Set("Content-Type", writer.FormDataContentType())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if valid {
				require.Equal(t, 204, rec.Code, rec.Body.String())
				require.True(t, called)
				field, conflict := requestmodel.ConflictingField(writer.FormDataContentType(), original)
				require.True(t, conflict, "multipart field conflicts remain owned by the upstream guard")
				require.Equal(t, "session", field)
			} else {
				require.Equal(t, 400, rec.Code, rec.Body.String())
				require.False(t, called)
			}
		})
	}
}

func TestGatewayJSONGuardMediaDoesNotTrustMultipartHeader(t *testing.T) {
	router := gin.New()
	router.POST("/v1/images/generations", RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 100), RejectConflictingRequestFields(), func(c *gin.Context) { t.Fatal("ambiguous JSON reached media parser") })
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"a","model":"b"}`))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=client")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, 400, rec.Code, rec.Body.String())
}
