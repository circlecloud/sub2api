package handler

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseLiveCallRequestMultipartPreservesSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	session := `{"model":"gpt-live-test","delegation":{"type":"client"},"instructions":"你好"}`
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("sdp", "v=0\r\n"))
	require.NoError(t, writer.WriteField("session", session))
	require.NoError(t, writer.Close())

	request := httptest.NewRequest("POST", "/v1/live", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = request

	parsed, err := parseLiveCallRequest(context)
	require.NoError(t, err)
	require.Equal(t, "v=0\r\n", parsed.SDP)
	require.JSONEq(t, session, string(parsed.Session))
	require.Equal(t, "client", jsonPathString(t, parsed.Session, "delegation", "type"))
}

func TestParseLiveCallRequestJSONPreservesSessionWithoutDelegation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	session := `{"model":"gpt-live-test","instructions":"standalone","a":{"id":1},"b":{"id":2},"big":123456789012345678901234567890,"literal":"{\"x\":1,\"x\":2}"}`
	body := `{"sdp":"v=0\\r\\n","session":` + session + `}`
	request := httptest.NewRequest("POST", "/backend-api/codex/realtime/calls", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = request

	parsed, err := parseLiveCallRequest(context)
	require.NoError(t, err)
	require.NotContains(t, string(parsed.Session), "delegation")
	require.Equal(t, session, string(parsed.Session))
	require.Equal(t, "standalone", jsonPathString(t, parsed.Session, "instructions"))
}

func TestParseLiveCallRequestRejectsInvalidJSONShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testCases := []string{
		`{"session":{"type":"quicksilver"}}`,
		`{"sdp":"v=0\\r\\n","session":[]}`,
		`{"sdp":"v=0\\r\\n","session":null}`,
		`{"sdp":"v=0\\r\\n","session":{"type":"quicksilver"}} {}`,
	}
	for _, body := range testCases {
		request := httptest.NewRequest("POST", "/backend-api/codex/realtime/calls", bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		context, _ := gin.CreateTestContext(httptest.NewRecorder())
		context.Request = request
		_, err := parseLiveCallRequest(context)
		require.Error(t, err)
	}
}

func TestParseLiveCallRequestRejectsDuplicateSessionKeys(t *testing.T) {
	for _, tc := range []struct{ name, session, field string }{
		{"escaped", `{"model":"gpt-live-test","m\u006fdel":"gpt-live-test"}`, "session.model"},
		{"same", `{"model":"gpt-live-test","model":"gpt-live-test"}`, "session.model"},
		{"case_alias", `{"model":"gpt-live-test","Model":"gpt-live-test"}`, "session.Model"},
		{"nested", `{"model":"gpt-live-test","metadata":{"key":1,"key":2}}`, "session.metadata.key"},
	} {
		for _, multipartBody := range []bool{false, true} {
			format := "json"
			if multipartBody {
				format = "multipart"
			}
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				var body bytes.Buffer
				contentType := "application/json"
				if multipartBody {
					writer := multipart.NewWriter(&body)
					require.NoError(t, writer.WriteField("sdp", "v=0\r\n"))
					require.NoError(t, writer.WriteField("session", tc.session))
					require.NoError(t, writer.Close())
					contentType = writer.FormDataContentType()
				} else {
					body.WriteString(`{"sdp":"v=0","session":` + tc.session + `}`)
				}
				original := bytes.Clone(body.Bytes())
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/live", &body)
				c.Request.Header.Set("Content-Type", contentType)
				parsed, err := parseLiveCallRequest(c)
				require.Nil(t, parsed)
				var fieldErr *middleware2.GatewayRequestFieldConflictError
				require.ErrorAs(t, err, &fieldErr)
				require.Equal(t, tc.field, fieldErr.Field)
				require.False(t, c.Writer.Written(), "parser leaves the only response write to its caller")
				reason, marked := middleware2.GetIngressRejectReason(c)
				require.True(t, marked)
				require.Equal(t, middleware2.IngressRejectConflictingRequestFields, reason)
				got, readErr := httputil.PeekRequestBodyWithPrealloc(c.Request)
				require.NoError(t, readErr)
				require.Equal(t, original, got)
			})
		}
	}
}

func TestParseLiveCallRequestRejectsDuplicateSessionFields(t *testing.T) {
	for _, multipartBody := range []bool{false, true} {
		var body bytes.Buffer
		contentType := "application/json"
		session := `{"model":"gpt-live-test"}`
		if multipartBody {
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("sdp", "v=0"))
			require.NoError(t, writer.WriteField("session", session))
			require.NoError(t, writer.WriteField("session", session))
			require.NoError(t, writer.Close())
			contentType = writer.FormDataContentType()
		} else {
			body.WriteString(`{"sdp":"v=0","session":` + session + `,"session":` + session + `}`)
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/live", &body)
		c.Request.Header.Set("Content-Type", contentType)
		parsed, err := parseLiveCallRequest(c)
		require.Nil(t, parsed)
		var fieldErr *middleware2.GatewayRequestFieldConflictError
		require.ErrorAs(t, err, &fieldErr)
		require.Equal(t, "session", fieldErr.Field, "multipart=%v", multipartBody)
	}
}

func TestLiveSidebandLocationMatchesCreateRoute(t *testing.T) {
	require.Equal(t, "/v1/live/call_123", liveSidebandLocation("/v1/live", "call_123"))
	require.Equal(
		t,
		"/backend-api/codex/call_123",
		liveSidebandLocation("/backend-api/codex/realtime/calls", "call_123"),
	)
}

func TestLiveEnabledForAPIKey(t *testing.T) {
	require.False(t, liveEnabledForAPIKey(nil))
	require.False(t, liveEnabledForAPIKey(&service.APIKey{}))
	require.False(t, liveEnabledForAPIKey(&service.APIKey{
		Group: &service.Group{Platform: service.PlatformOpenAI},
	}))
	require.False(t, liveEnabledForAPIKey(&service.APIKey{
		Group: &service.Group{Platform: service.PlatformAnthropic, AllowLive: true},
	}))
	require.True(t, liveEnabledForAPIKey(&service.APIKey{
		Group: &service.Group{Platform: service.PlatformOpenAI, AllowLive: true},
	}))
	require.True(t, liveEnabledForAPIKey(&service.APIKey{
		Group: &service.Group{Platform: service.PlatformComposite, AllowLive: true},
	}))
}

func TestLiveAttestationErrorIsExplicit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)

	(&OpenAIGatewayHandler{}).writeLiveCreateError(context, &service.LiveAttestationUnavailableError{
		Reason: "Live attestation is only supported when Sub2API runs on macOS",
	})

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), "Sub2API runs on macOS")
}

func jsonPathString(t *testing.T, raw json.RawMessage, keys ...string) string {
	t.Helper()
	var value any
	require.NoError(t, json.Unmarshal(raw, &value))
	current := value
	for _, key := range keys {
		object, ok := current.(map[string]any)
		require.True(t, ok)
		current = object[key]
	}
	result, ok := current.(string)
	require.True(t, ok)
	return result
}
