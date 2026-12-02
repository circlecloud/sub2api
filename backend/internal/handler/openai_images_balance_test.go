//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImagesOtherFailoverErrorsPreserveSemantics(t *testing.T) {
	for _, streamStarted := range []bool{false, true} {
		for _, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
			if streamStarted {
				c.Header("Content-Type", "text/event-stream")
				c.Writer.Flush()
			}
			(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
				StatusCode: status, ClientStatusCode: status, ClientMessage: "original error",
				ResponseHeaders: http.Header{"Retry-After": []string{"17"}},
			}, streamStarted)
			wantType := "upstream_error"
			if status == http.StatusTooManyRequests {
				wantType = "rate_limit_error"
			}
			response := recorder.Result()
			require.NoError(t, response.Body.Close())
			payload := recorder.Body.String()
			if streamStarted {
				require.Equal(t, http.StatusOK, response.StatusCode)
				require.NotContains(t, response.Header, "Retry-After")
				require.Equal(t, "text/event-stream", response.Header.Get("Content-Type"))
				require.True(t, strings.HasPrefix(payload, "event: error\ndata: "))
				payload = strings.TrimSpace(strings.TrimPrefix(payload, "event: error\ndata: "))
			} else {
				require.Equal(t, status, response.StatusCode)
				if status == http.StatusTooManyRequests {
					require.Equal(t, "17", response.Header.Get("Retry-After"))
				} else {
					require.NotContains(t, response.Header, "Retry-After")
				}
			}
			require.True(t, gjson.Valid(payload))
			require.Equal(t, wantType, gjson.Get(payload, "error.type").String())
			require.Equal(t, "original error", gjson.Get(payload, "error.message").String())
			require.Equal(t, errorReasonFailoverExhausted, gjson.Get(payload, "error.reason").String())
			require.False(t, gjson.Get(payload, "error.code").Exists())
		}
	}
}

func TestOpenAIImagesBalanceExhaustionPreservesMachineReadableCause(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, streamStarted := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
		if streamStarted {
			c.Header("Content-Type", "text/event-stream")
			c.Writer.WriteHeaderNow()
			c.Writer.Flush()
		}
		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:       http.StatusBadGateway,
			Reason:           service.OpenAIImagesInsufficientBalanceReason,
			ClientStatusCode: http.StatusPaymentRequired,
			ClientMessage:    service.OpenAIImagesInsufficientBalanceMessage,
			ResponseHeaders:  http.Header{"Retry-After": []string{"23"}, "X-Request-Id": []string{"req-images-balance"}},
		}, streamStarted)
		// Only explicit upstream 429 rate limits carry a usable cooldown (#8560, #8938).
		require.Empty(t, recorder.Header().Get("Retry-After"))
		response := recorder.Result()
		require.NoError(t, response.Body.Close())
		require.NotContains(t, response.Header, "Retry-After")
		payload := recorder.Body.String()
		if streamStarted {
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.Equal(t, "text/event-stream", response.Header.Get("Content-Type"))
			require.True(t, strings.HasPrefix(payload, "event: error\ndata: "))
			payload = strings.TrimSpace(strings.TrimPrefix(payload, "event: error\ndata: "))
			require.True(t, service.OpenAIImageStreamErrorCommunicated(c))
		} else {
			require.Equal(t, http.StatusPaymentRequired, response.StatusCode)
		}
		require.True(t, gjson.Valid(payload))
		require.Equal(t, "upstream_error", gjson.Get(payload, "error.type").String())
		require.Equal(t, service.OpenAIImagesInsufficientBalanceMessage, gjson.Get(payload, "error.message").String())
		require.Equal(t, service.OpenAIImagesInsufficientBalanceCode, gjson.Get(payload, "error.code").String())
	}
}
