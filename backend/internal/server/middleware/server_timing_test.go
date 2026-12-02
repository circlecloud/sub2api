package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/gin-gonic/gin"
)

func runServerTimingRequest(
	t *testing.T,
	enabled bool,
	path string,
	adminMarker string,
	userMarker string,
	role string,
	handler gin.HandlerFunc,
) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(ServerTiming(enabled))
	engine.Any("/*path", func(c *gin.Context) {
		if role != "" {
			c.Set(string(ContextKeyUserRole), role)
		}
		handler(c)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	if adminMarker != "" {
		request.Header.Set(servertiming.AdminUIHeader, adminMarker)
	}
	if userMarker != "" {
		request.Header.Set(servertiming.UserUIHeader, userMarker)
	}
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestServerTimingScopesAndRoleGate(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		path        string
		adminMarker string
		userMarker  string
		role        string
		wantHeader  bool
	}{
		{name: "disabled", enabled: false, path: "/api/v1/admin/users", role: "admin"},
		{name: "admin API path", enabled: true, path: "/api/v1/admin/users", role: "admin", wantHeader: true},
		{name: "shared API marked by admin UI", enabled: true, path: "/api/v1/groups/available", adminMarker: "1", role: "admin", wantHeader: true},
		{name: "user role on allowlisted path", enabled: true, path: "/api/v1/groups/available", role: "user", wantHeader: true},
		{name: "user role with user UI marker on allowlisted path", enabled: true, path: "/api/v1/keys", userMarker: "1", role: "user", wantHeader: true},
		{name: "user role cannot use admin marker on non-user path", enabled: true, path: "/api/v1/settings/public", adminMarker: "1", role: "user"},
		{name: "user marker alone does not authorize non-user path", enabled: true, path: "/api/v1/settings/public", userMarker: "1", role: "user"},
		{name: "unauthenticated public request", enabled: true, path: "/api/v1/settings/public", adminMarker: "1"},
		{name: "unauthenticated user path", enabled: true, path: "/api/v1/keys"},
		{name: "unmarked shared API still scopes by path for admin", enabled: true, path: "/api/v1/groups/available", role: "admin", wantHeader: true},
		{name: "invalid admin marker on non-scoped path", enabled: true, path: "/api/v1/settings/public", adminMarker: "true", role: "admin"},
		{name: "admin prefix boundary", enabled: true, path: "/api/v1/administrator", role: "admin"},
		{name: "auth me path", enabled: true, path: "/api/v1/auth/me", role: "user", wantHeader: true},
		{name: "payment user path", enabled: true, path: "/api/v1/payment/plans", role: "user", wantHeader: true},
		{name: "payment public excluded", enabled: true, path: "/api/v1/payment/public/orders/verify", userMarker: "1", role: "user"},
		{name: "payment webhook excluded", enabled: true, path: "/api/v1/payment/webhook/stripe", userMarker: "1", role: "user"},
		{name: "channel monitors path", enabled: true, path: "/api/v1/channel-monitors/1/status", role: "user", wantHeader: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := runServerTimingRequest(t, tt.enabled, tt.path, tt.adminMarker, tt.userMarker, tt.role, func(c *gin.Context) {
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			header := recorder.Header().Get(servertiming.HeaderName)
			if tt.wantHeader && header == "" {
				t.Fatalf("%s header missing", servertiming.HeaderName)
			}
			if !tt.wantHeader && header != "" {
				t.Fatalf("unexpected %s header: %q", servertiming.HeaderName, header)
			}
			if header != "" && (!strings.Contains(header, "total;dur=") || !strings.Contains(header, `cache;desc="bypass"`)) {
				t.Fatalf("incomplete timing header: %q", header)
			}
		})
	}
}

func TestIsUserTimingPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/api/v1/auth/me", true},
		{"/api/v1/auth/revoke-all-sessions", true},
		{"/api/v1/auth/oauth/bind-token", true},
		{"/api/v1/auth/login", false},
		{"/api/v1/user", true},
		{"/api/v1/user/profile", true},
		{"/api/v1/user/totp/status", true},
		{"/api/v1/keys", true},
		{"/api/v1/keys/12", true},
		{"/api/v1/groups/available", true},
		{"/api/v1/groups/rates", true},
		{"/api/v1/groups", false},
		{"/api/v1/channels/available", true},
		{"/api/v1/channels", false},
		{"/api/v1/usage/stats", true},
		{"/api/v1/announcements", true},
		{"/api/v1/redeem/history", true},
		{"/api/v1/subscriptions/active", true},
		{"/api/v1/channel-monitors", true},
		{"/api/v1/payment/config", true},
		{"/api/v1/payment/orders/my", true},
		{"/api/v1/payment/public/orders/verify", false},
		{"/api/v1/payment/webhook/easypay", false},
		{"/api/v1/admin/users", false},
		{"/api/v1/settings/public", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isUserTimingPath(tt.path); got != tt.want {
				t.Fatalf("isUserTimingPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestServerTimingCollectorIsRequestScoped(t *testing.T) {
	active := false
	recorder := runServerTimingRequest(t, true, "/api/v1/keys", "1", "", "admin", func(c *gin.Context) {
		active = servertiming.Active(c.Request.Context())
		c.Status(http.StatusNoContent)
	})
	if !active {
		t.Fatal("collector was not attached to marked request context")
	}
	if recorder.Header().Get(servertiming.HeaderName) == "" {
		t.Fatal("timing header missing from status-only response")
	}
}

func TestServerTimingCollectorForUserUIMarker(t *testing.T) {
	active := false
	// Use a non-allowlisted path so collection depends on the user UI marker.
	recorder := runServerTimingRequest(t, true, "/api/v1/settings/public", "", "1", "admin", func(c *gin.Context) {
		active = servertiming.Active(c.Request.Context())
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	if !active {
		t.Fatal("collector was not attached for user UI marker")
	}
	// Admin role may emit even when the path is not user-allowlisted.
	if recorder.Header().Get(servertiming.HeaderName) == "" {
		t.Fatal("admin timing header missing for user-UI-marked request")
	}
}

func TestServerTimingFinalizesBeforeEarlyCommit(t *testing.T) {
	recorder := runServerTimingRequest(t, true, "/api/v1/admin/stream", "", "", "admin", func(c *gin.Context) {
		c.Status(http.StatusAccepted)
		c.Writer.WriteHeaderNow()
	})
	if got := recorder.Header().Get(servertiming.HeaderName); got == "" {
		t.Fatal("timing header was not written before response commit")
	}
}

func TestServerTimingFinalizesOnFlush(t *testing.T) {
	recorder := runServerTimingRequest(t, true, "/api/v1/admin/export", "", "", "admin", func(c *gin.Context) {
		c.Writer.Flush()
	})
	if got := recorder.Header().Get(servertiming.HeaderName); got == "" {
		t.Fatal("timing header was not written before stream flush")
	}
}

func TestServerTimingStatusResponses(t *testing.T) {
	tests := []struct {
		name   string
		status int
	}{
		{name: "not modified", status: http.StatusNotModified},
		{name: "internal error", status: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := runServerTimingRequest(t, true, "/api/v1/admin/test", "", "", "admin", func(c *gin.Context) {
				c.Status(tt.status)
			})
			if recorder.Code != tt.status {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.status)
			}
			if got := recorder.Header().Get(servertiming.HeaderName); got == "" {
				t.Fatalf("timing header missing from status %d response", tt.status)
			}
		})
	}
}

func TestServerTimingResponseWriterUnwraps(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	baseWriter := c.Writer
	writer := &serverTimingResponseWriter{ResponseWriter: baseWriter}
	if got := writer.Unwrap(); got != baseWriter {
		t.Fatalf("Unwrap() = %T, want original Gin writer", got)
	}
}

func TestServerTimingCacheOutcome(t *testing.T) {
	tests := []struct {
		name       string
		headerName string
		value      string
		want       string
	}{
		{name: "snapshot hit", headerName: snapshotCacheHeader, value: "hit", want: "hit"},
		{name: "usage miss", headerName: usageCacheHeader, value: "MISS", want: "miss"},
		{name: "invalid", headerName: snapshotCacheHeader, value: "stale", want: "bypass"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := runServerTimingRequest(t, true, "/api/v1/admin/dashboard", "", "", "admin", func(c *gin.Context) {
				c.Header(tt.headerName, tt.value)
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			want := `cache;desc="` + tt.want + `"`
			if got := recorder.Header().Get(servertiming.HeaderName); !strings.Contains(got, want) {
				t.Fatalf("timing header %q does not contain %q", got, want)
			}
		})
	}
}

type timingFlushResultWriter struct {
	*httptest.ResponseRecorder
	err   error
	calls int
}

func (w *timingFlushResultWriter) FlushError() error {
	w.calls++
	w.ResponseRecorder.Flush()
	return w.err
}

func TestServerTimingObservedFlushPreservesHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, result := range []struct {
		name string
		err  error
	}{
		{name: "success"},
		{name: "failure", err: io.ErrClosedPipe},
		{name: "unobserved", err: httputil.ErrFlushUnobserved},
		{name: "mixed failure", err: errors.Join(httputil.ErrFlushUnobserved, io.ErrClosedPipe)},
	} {
		for _, call := range []string{"observed", "controller", "void"} {
			t.Run(result.name+"/"+call, func(t *testing.T) {
				bottom := &timingFlushResultWriter{ResponseRecorder: httptest.NewRecorder(), err: result.err}
				engine := gin.New()
				engine.Use(ServerTiming(true))
				var committedHeader string
				engine.GET("/api/v1/admin/stream", func(c *gin.Context) {
					c.Set(string(ContextKeyUserRole), "admin")
					c.Header(usageCacheHeader, "miss")
					c.Status(http.StatusAccepted)
					var err error
					switch call {
					case "observed":
						err = httputil.FlushResponseWriter(c.Writer)
					case "controller":
						err = http.NewResponseController(c.Writer).Flush()
					default:
						c.Writer.Flush()
					}
					if call != "void" {
						wantErr := result.err
						if call == "controller" && wantErr == httputil.ErrFlushUnobserved {
							wantErr = nil
						}
						if err != wantErr {
							t.Fatalf("flush error = %v, want original %v", err, wantErr)
						}
					}
					if !c.Writer.Written() {
						t.Fatal("flush did not commit Gin headers")
					}
					committedHeader = bottom.Result().Header.Get(servertiming.HeaderName)
					if !strings.Contains(committedHeader, `cache;desc="miss"`) {
						t.Fatalf("timing header was not finalized before flush: %q", committedHeader)
					}
					c.Header(usageCacheHeader, "hit")
				})
				engine.ServeHTTP(bottom, httptest.NewRequest(http.MethodGet, "/api/v1/admin/stream", nil))
				if bottom.calls != 1 {
					t.Fatalf("underlying flush called %d times, want 1", bottom.calls)
				}
				if bottom.Code != http.StatusAccepted {
					t.Fatalf("committed status = %d, want %d", bottom.Code, http.StatusAccepted)
				}
				if got := bottom.Header().Get(servertiming.HeaderName); got != committedHeader {
					t.Fatalf("timing header finalized twice: %q, initially %q", got, committedHeader)
				}
			})
		}
	}
}

func TestServerTimingResponseHeaderForWebSocket(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/ops/ws/qps", nil)
	collector := servertiming.New(time.Now())
	c.Request = c.Request.WithContext(servertiming.WithCollector(c.Request.Context(), collector))
	c.Set(string(ContextKeyUserRole), "admin")

	header := ServerTimingResponseHeader(c)
	if header.Get(servertiming.HeaderName) == "" {
		t.Fatal("WebSocket response header missing timing value")
	}

	c.Set(string(ContextKeyUserRole), "user")
	if got := ServerTimingResponseHeader(c); got != nil {
		t.Fatalf("non-admin WebSocket received timing header: %#v", got)
	}
}
