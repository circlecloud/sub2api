//go:build unit

package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestProxyHandlerUpdateCredentialPresence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	check := func(name, body string, username, password *string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			svc := &proxyPartialUpdateService{}
			router := gin.New()
			router.PUT("/proxies/:id", NewProxyHandler(svc).Update)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/proxies/9", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotNil(t, svc.input)
			require.Equal(t, username, svc.input.Username)
			require.Equal(t, password, svc.input.Password)
		})
	}
	empty, username, password, whitespace := "", "user", " pass ", "  "
	check("omitted", `{"status":"inactive"}`, nil, nil)
	check("null preserves", `{"username":null,"password":null}`, nil, nil)
	check("clear both", `{"username":"","password":""}`, &empty, &empty)
	check("clear username only", `{"username":""}`, &empty, nil)
	check("clear password only", `{"password":""}`, nil, &empty)
	// The handler trims usernames but preserves passwords for service normalization using the final protocol.
	check("padded password passes through", `{"username":" user ","password":" pass "}`, &username, &password)
	check("whitespace password passes through", `{"username":"  ","password":"  "}`, &empty, &whitespace)
}
