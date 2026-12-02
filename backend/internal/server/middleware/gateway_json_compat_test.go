package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayJSONGuardPreservesMultipartPreamble(t *testing.T) {
	for _, path := range []string{"/v1/live", "/v1/images/edits"} {
		for _, preamble := range []string{"\r\n", "client preamble\r\n", "client preamble\n"} {
			for _, valid := range []bool{true, false} {
				t.Run(path+"/"+preamble+strconv.FormatBool(valid), func(t *testing.T) {
					var wire bytes.Buffer
					writer := multipart.NewWriter(&wire)
					session := `{"model":"gpt-live"}`
					if !valid {
						session = `{"model":"gpt-live","model":"other"}`
					}
					require.NoError(t, writer.WriteField("session", session))
					require.NoError(t, writer.WriteField("sdp", "v=0\r\nnot JSON"))
					file, err := writer.CreateFormFile("file", "file.bin")
					require.NoError(t, err)
					_, err = file.Write([]byte{0, 255, 1, 2})
					require.NoError(t, err)
					require.NoError(t, writer.Close())
					original := append([]byte(preamble), wire.Bytes()...)
					called := false
					router := gin.New()
					router.POST(path, RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 100), RejectConflictingRequestFields(), func(c *gin.Context) {
						called = true
						got, err := io.ReadAll(c.Request.Body)
						require.NoError(t, err)
						require.Equal(t, original, got)
						c.Status(204)
					})
					req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(original))
					req.Header.Set("Content-Type", writer.FormDataContentType())
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					if !valid {
						require.Equal(t, 400, rec.Code, rec.Body.String())
						require.False(t, called)
					} else {
						require.Equal(t, 204, rec.Code, rec.Body.String())
						require.True(t, called)
					}
				})
			}
		}
	}
}

func TestGatewayJSONGuardRawAudioReachesLocalUpstreamUnchanged(t *testing.T) {
	for _, payload := range []struct {
		name string
		body []byte
	}{
		{"riff", []byte{'R', 'I', 'F', 'F', 0, 255, 1, 2, 3, 0}},
		{"object_delimiter", []byte{'{', 0, 1, 2}},
		{"array_delimiter", []byte{'[', 0, 1, 2}},
		{"control_samples", []byte{'{', 1, 2, 3}},
		{"invalid_utf8", []byte{'[', 255, 254, 125}},
		{"printable_object_samples", []byte("{A")},
		{"printable_array_samples", []byte("[A")},
	} {
		for _, contentType := range []string{"audio/wav", "application/octet-stream"} {
			t.Run(payload.name+"/"+contentType, func(t *testing.T) {
				body := payload.body
				calls := 0
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					got, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.Equal(t, body, got)
					require.Equal(t, contentType, r.Header.Get("Content-Type"))
					w.WriteHeader(204)
				}))
				defer upstream.Close()
				router := gin.New()
				router.POST("/v1/stt", RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 100), func(c *gin.Context) {
					req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, upstream.URL, c.Request.Body)
					require.NoError(t, err)
					req.Header.Set("Content-Type", c.GetHeader("Content-Type"))
					response, err := upstream.Client().Do(req)
					require.NoError(t, err)
					defer response.Body.Close()
					c.Status(response.StatusCode)
				})
				req := httptest.NewRequest(http.MethodPost, "/v1/stt", bytes.NewReader(body))
				req.Header.Set("Content-Type", contentType)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, 204, rec.Code, rec.Body.String())
				require.Equal(t, 1, calls)
			})
		}
	}
}

func TestGatewayJSONGuardVoiceJSONCannotUseBinaryHeadersToBypassValidation(t *testing.T) {
	for _, contentType := range []string{"audio/wav", "application/octet-stream"} {
		for _, legacyUTF8 := range []bool{false, true} {
			t.Run(contentType+strconv.FormatBool(legacyUTF8), func(t *testing.T) {
				body := []byte(`{"model":"a","model":"b","input":"hello"}`)
				if legacyUTF8 {
					body = bytes.Replace(body, []byte("hello"), []byte{255}, 1)
				}
				router := gin.New()
				router.POST("/v1/tts", RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 100), RejectConflictingRequestFields(), func(c *gin.Context) { t.Fatal("duplicate JSON reached voice forwarding") })
				req := httptest.NewRequest(http.MethodPost, "/v1/tts", bytes.NewReader(body))
				req.Header.Set("Content-Type", contentType)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, 400, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), `declares field \"model\" more than once`)
			})
		}
	}
}

func TestGatewayJSONGuardJSONContractsRejectMalformedBinaryLookingBodies(t *testing.T) {
	for _, tc := range []struct{ path, contentType string }{
		{"/v1/stt", "application/json"},
		{"/v1/tts", "application/problem+json"},
		{"/v1/responses", "audio/wav"},
		{"/v1/search", "application/octet-stream"},
	} {
		for _, body := range []string{"{A", "[A"} {
			t.Run(tc.path+tc.contentType+body, func(t *testing.T) {
				router := gin.New()
				router.POST(tc.path, RequestBodyLimit(1<<20), GatewayJSONBodyGuard(1<<20, 100), func(c *gin.Context) { t.Fatal("invalid JSON reached a JSON handler") })
				req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body))
				req.Header.Set("Content-Type", tc.contentType)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, 400, rec.Code, rec.Body.String())
			})
		}
	}
}

func TestGatewayJSONGuardSkipsNonJSONRoutes(t *testing.T) {
	for _, tc := range []struct{ method, path string }{{http.MethodGet, "/v1/responses"}, {http.MethodGet, "/v1/models"}, {http.MethodPost, "/v1/files"}, {http.MethodPost, "/v1/images/batches/:id/cancel"}, {http.MethodDelete, "/v1/images/batches/:id"}} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			router := gin.New()
			called := false
			router.Handle(tc.method, tc.path, GatewayJSONBodyGuard(1<<20, 100), func(c *gin.Context) { called = true; c.Status(204) })
			req := httptest.NewRequest(tc.method, strings.ReplaceAll(tc.path, ":id", "one"), gatewayJSONReadError{err: io.ErrUnexpectedEOF})
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Upgrade", "websocket")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, 204, rec.Code)
			require.True(t, called)
		})
	}
}

func TestGatewayJSONGuardTextWireAndNormalizedLimitsRemainSeparate(t *testing.T) {
	raw := `{"input":"` + strings.Repeat("\n", 16) + `"}`
	normalized := strings.ReplaceAll(raw, "\n", `\u000a`)
	require.Less(t, len(raw), 32)
	require.Greater(t, len(normalized), 32)
	for _, compressed := range []bool{false, true} {
		t.Run(strconv.FormatBool(compressed), func(t *testing.T) {
			var wire bytes.Buffer
			if compressed {
				writer := gzip.NewWriter(&wire)
				_, err := writer.Write([]byte(raw))
				require.NoError(t, err)
				require.NoError(t, writer.Close())
			} else {
				wire.WriteString(raw)
			}
			// The wire fits the existing text limit; expansion only uses MaxBodySize.
			router := gin.New()
			router.POST("/v1/systemone", RequestBodyLimit(1024), GatewayJSONBodyGuard(1024, 64), func(c *gin.Context) {
				got, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, normalized, string(got))
				require.Equal(t, int64(len(normalized)), c.Request.ContentLength)
				if compressed {
					require.Empty(t, c.GetHeader("Content-Encoding"))
					require.Empty(t, c.GetHeader("Content-Length"))
				} else {
					require.Equal(t, strconv.Itoa(len(normalized)), c.GetHeader("Content-Length"))
				}
				c.Status(204)
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/systemone", &wire)
			req.Header.Set("Content-Length", strconv.Itoa(wire.Len()))
			if compressed {
				req.Header.Set("Content-Encoding", "gzip")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, 204, rec.Code, rec.Body.String())
		})
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err := writer.Write([]byte(`{"input":"` + strings.Repeat("a", 1000) + `"}`))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.Less(t, compressed.Len(), 64)
	router := gin.New()
	router.POST("/v1/alpha/search", RequestBodyLimit(2048), GatewayJSONBodyGuard(2048, 64), func(c *gin.Context) { c.Status(204) })
	req := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", &compressed)
	req.Header.Set("Content-Encoding", "gzip")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, 204, rec.Code, rec.Body.String())
}
