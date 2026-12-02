package exceldashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDetachedSharedArrayRemainsFullyChargedAfterObservationSaved(t *testing.T) {
	for _, capture := range []bool{false, true} {
		t.Run(map[bool]string{false: "business only", true: "dashboard enabled"}[capture], func(t *testing.T) {
			store, _ := openTestStore(t)
			const capacity = 32
			budget := httputil.NewBodyMemoryBudget(capacity)
			observationBudget := httputil.NewBodyMemoryBudget(capacity)
			store.bodyMemory = observationBudget
			router := gin.New()
			if capture {
				router.Use(store.Middleware(CaptureText | CaptureImage))
			}
			var releaseTask, releaseCapture func()
			var retainedBody []byte
			router.POST("/responses", func(c *gin.Context) {
				ctx, releaseIngress := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), budget)
				defer releaseIngress()
				body := make([]byte, 3, capacity)
				require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, int64(cap(body))))
				SetClientRequestWire(ctx, body, "application/json", "")
				taskCtx, release, err := DetachAsyncBodyMemory(ctx, body)
				require.NoError(t, err)
				releaseTask = release
				retainedBody = body
				releaseCapture = RetainAsync(taskCtx)
				Start(taskCtx, 1, "excel")
				c.Status(http.StatusAccepted)
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/responses", nil))
			require.Equal(t, http.StatusAccepted, response.Code)
			require.Equal(t, capacity, cap(retainedBody))
			probe, releaseProbe := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer releaseProbe()
			require.ErrorIs(t, httputil.ReserveRequestBodyMemory(probe, 1), httputil.ErrRequestBodyMemoryBudget,
				"the detached task still owns the whole shared array after ingress cleanup")
			observed, releaseObserved := httputil.WithRequestBodyMemoryBudget(context.Background(), observationBudget)
			defer releaseObserved()
			require.NoError(t, httputil.ReserveRequestBodyMemory(observed, capacity), "saved observation released its own charge")
			releaseCapture()
			releaseTask()
			releaseTask()
			require.NoError(t, httputil.ReserveRequestBodyMemory(probe, capacity), "task cleanup releases the entire array exactly once")
		})
	}
}

func TestObservationBodyMemoryReleaseBoundaries(t *testing.T) {
	for _, mode := range []string{"inactive", "active", "empty", "async inactive", "async active"} {
		t.Run(mode, func(t *testing.T) {
			store, _ := openTestStore(t)
			const limit = 32
			store.bodyMemory = httputil.NewBodyMemoryBudget(limit)
			probe := func(wantFree bool) {
				ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), store.bodyMemory)
				defer release()
				err := httputil.ReserveRequestBodyMemory(ctx, limit)
				if wantFree {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, httputil.ErrRequestBodyMemoryBudget)
				}
			}
			router := gin.New()
			router.Use(store.Middleware(CaptureText | CaptureImage))
			var releaseTask func()
			var taskCtx context.Context
			router.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				body := make([]byte, 3, limit)
				if mode == "empty" {
					body = nil
				}
				SetClientRequestWire(ctx, body, "application/json", "")
				probe(mode == "empty")
				// Repeated input observation keeps the immutable first wire body and
				// cannot allocate or leak another reservation.
				SetClientRequestWire(ctx, make([]byte, 64), "application/json", "")
				if mode == "active" || mode == "empty" {
					Start(ctx, 1, "excel")
					probe(true)
				}
				if mode == "async inactive" || mode == "async active" {
					taskCtx = ctx
					releaseTask = RetainAsync(ctx)
				}
			})
			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
			if releaseTask != nil {
				probe(false)
				if mode == "async active" {
					Start(taskCtx, 1, "excel")
					probe(true)
				}
				releaseTask()
				releaseTask()
			}
			probe(true)
			page, err := store.List(t.Context(), false, "", 1, 20)
			require.NoError(t, err)
			if mode == "inactive" || mode == "async inactive" {
				require.Empty(t, page.Items)
			} else {
				require.Len(t, page.Items, 1)
				if mode == "empty" {
					require.Equal(t, int64(0), *page.Items[0].ClientRequestSize)
				}
			}
		})
	}
}

func TestDetachAsyncBodyMemoryKeepsTasksWithinTheirExistingBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte("task body")
	wire := []byte("original wire body")
	for _, tc := range []struct {
		name              string
		wire              []byte
		budget            int64
		observationBudget int64
		wantGap           bool
	}{
		{"shared body", body, int64(len(body)), int64(cap(body)), false},
		{"separate wire body", wire, int64(len(body)), int64(cap(wire)), false},
		{"observation budget exhausted", wire, int64(len(body)), 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			store.bodyMemory = httputil.NewBodyMemoryBudget(tc.observationBudget)
			router := gin.New()
			router.Use(store.Middleware(CaptureText | CaptureImage))
			router.POST("/responses", func(c *gin.Context) {
				ctx, releaseIngress := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), httputil.NewBodyMemoryBudget(tc.budget))
				defer releaseIngress()
				require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, int64(len(body))))
				SetClientRequestWire(ctx, tc.wire, "application/json", "")
				taskCtx, releaseTask, err := DetachAsyncBodyMemory(ctx, body)
				require.NoError(t, err)
				defer releaseTask()
				require.Error(t, httputil.ReserveRequestBodyMemory(taskCtx, 1))
				Start(taskCtx, 42, "Excel")
				c.Status(http.StatusAccepted)
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/responses", nil))
			require.Equal(t, http.StatusAccepted, w.Code)
			ctx := context.Background()
			page, err := store.List(ctx, false, "", 1, 20)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			id := page.Items[0].ID
			if !tc.wantGap {
				meta := assertBody(t, store, id, ClientRequest, 0, string(tc.wire))
				require.Equal(t, StateComplete, meta.State)
				return
			}
			detail, err := store.Detail(ctx, id)
			require.NoError(t, err)
			require.Equal(t, StateUnavailable, detail.ClientRequest.State)
			require.Equal(t, int64(len(tc.wire)), detail.ClientRequest.Size)
			require.Zero(t, detail.ClientRequest.StoredSize)
			require.Contains(t, detail.ClientRequest.Error, "observation memory budget")
			require.False(t, detail.HasError)
			require.Equal(t, "incomplete", *detail.CaptureState)
			_, _, err = store.OpenBody(ctx, id, ClientRequest, 0)
			require.ErrorIs(t, err, ErrNotFound)
		})
	}
}
