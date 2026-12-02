package exceldashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminRoutesStreamOriginalBodyWithAttachmentHeaders(t *testing.T) {
	store, _ := openTestStore(t)
	const requestID = "forwarded-request-id"
	payload := "<script>bad()</script>\x00\xff" + strings.Repeat("bytes!", 256*1024)
	engine := gin.New()
	gateway := engine.Group("/gateway")
	gateway.Use(store.Middleware(CaptureText))
	gateway.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		SetClientRequestWire(ctx, []byte(payload), "text/html", "gzip")
		Start(ctx, 101, "dashboard excel")
		c.Status(http.StatusNoContent)
	})
	admin := engine.Group("/admin", func(c *gin.Context) {
		if c.GetHeader("Authorization") != "admin-test-token" {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	store.RegisterAdminRoutes(admin)
	request := httptest.NewRequest(http.MethodPost, "/gateway/responses", nil)
	request = request.WithContext(context.WithValue(request.Context(), ctxkey.RequestID, requestID))
	engine.ServeHTTP(httptest.NewRecorder(), request)
	lookup := func(path, auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/admin/excel-dashboard"+path, nil)
		r.Header.Set("Authorization", auth)
		result := httptest.NewRecorder()
		engine.ServeHTTP(result, r)
		return result
	}
	list := lookup("?request_id="+requestID, "admin-test-token")
	require.Equal(t, http.StatusOK, list.Code)
	var page struct {
		Code int  `json:"code"`
		Data Page `json:"data"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &page))
	require.Zero(t, page.Code)
	require.Len(t, page.Data.Items, 1)
	require.Equal(t, requestID, page.Data.Items[0].RequestID)
	path := "/" + page.Data.Items[0].ID
	detail := lookup(path, "admin-test-token")
	require.Equal(t, http.StatusOK, detail.Code)
	require.Contains(t, detail.Body.String(), `"content_type":"text/html"`)
	require.Contains(t, detail.Body.String(), `"content_encoding":"gzip"`)
	require.NotContains(t, detail.Body.String(), "<script>")
	body := lookup(path+"/body/client_request", "admin-test-token")
	require.Equal(t, http.StatusOK, body.Code)
	require.Equal(t, payload, body.Body.String())
	require.Equal(t, "application/octet-stream", body.Header().Get("Content-Type"))
	require.Equal(t, "nosniff", body.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "no-store", body.Header().Get("Cache-Control"))
	require.Equal(t, `attachment; filename="client_request.body"`, body.Header().Get("Content-Disposition"))
	require.Empty(t, body.Header().Get("Content-Encoding"))
	require.Equal(t, http.StatusUnauthorized, lookup(path+"/body/client_request", "").Code)
	require.Equal(t, http.StatusNotFound, lookup(path+"/body/upstream_response?attempt=1", "admin-test-token").Code)
}
