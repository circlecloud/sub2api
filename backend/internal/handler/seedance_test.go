//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSeedanceHandlerCreateGates(t *testing.T) {
	for _, scenario := range []string{"permission", "audit", "oauth"} {
		t.Run(scenario, func(t *testing.T) {
			h, slots, _, upstream := newGrokMediaSlotHandler(t, scenario == "oauth", false, service.PlatformOpenAI)
			c, w := grokMediaSlotContext(context.Background(), true)
			key, _ := middleware.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":"doubao-seedance","content":[{"type":"text","text":"waves"}]}`))
			engine := blockingHandlerPromptEngine()
			switch scenario {
			case "permission":
				key.Group.AllowImageGeneration = false
			case "audit":
				h.securityAuditCoordinator = securityaudit.NewCoordinator(nil, engine)
			}
			h.SeedanceTasks(c)
			want := http.StatusForbidden
			if scenario == "oauth" {
				want = http.StatusServiceUnavailable
			}
			require.Equal(t, want, w.Code, w.Body.String())
			if scenario == "audit" {
				evaluated, _, requests := engine.snapshot()
				require.Equal(t, 1, evaluated)
				require.Len(t, requests, 1)
				require.Equal(t, service.ContentModerationProtocolOpenAIImages, requests[0].Protocol)
				require.Contains(t, string(requests[0].Body), "waves")
			}
			require.Zero(t, upstream.calls)
			require.Zero(t, slots.acquired)
			slots.assertReleased(t)
		})
	}
}

func TestSeedanceHandlerCreateBodyAndFailure(t *testing.T) {
	for _, empty := range []bool{true, false} {
		t.Run(map[bool]string{true: "empty body", false: "upstream failure"}[empty], func(t *testing.T) {
			h, slots, _, upstream := newGrokMediaSlotHandler(t, false, false, service.PlatformOpenAI)
			h.cfg.Gateway.ImageConcurrency = config.ImageConcurrencyConfig{Enabled: true, MaxConcurrentRequests: 1, OverflowMode: config.ImageConcurrencyOverflowModeReject}
			upstream.call = func(*http.Request, int64) (*http.Response, error) {
				h.imageLimiter.mu.Lock()
				active := h.imageLimiter.active
				h.imageLimiter.mu.Unlock()
				require.Equal(t, 1, active, "failed creation must hold an image slot while forwarding")
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"QuotaExceeded"}}`))}, nil
			}
			c, w := grokMediaSlotContext(context.Background(), true)
			key, _ := middleware.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			body := ""
			if !empty {
				body = `{"model":"doubao-seedance","content":[{"type":"text","text":"waves"}]}`
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
			h.SeedanceTasks(c)
			if empty {
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				require.Zero(t, upstream.calls)
			} else {
				require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
				require.Equal(t, 1, upstream.calls)
				require.Positive(t, slots.acquired)
			}
			h.imageLimiter.mu.Lock()
			active, waiting := h.imageLimiter.active, h.imageLimiter.waiting
			h.imageLimiter.mu.Unlock()
			require.Zero(t, active)
			require.Zero(t, waiting)
			slots.assertReleased(t)
		})
	}
}

func TestSeedanceHandlerUnavailableOwnerDoesNotEscape(t *testing.T) {
	for _, scenario := range []string{"disabled", "capability revoked", "platform changed", "shadow"} {
		t.Run(scenario, func(t *testing.T) {
			var accounts []service.Account
			h, slots, bindings, upstream := newGrokMediaSlotHandlerConfigured(t, false, false, func(current []service.Account) { accounts = current }, service.PlatformOpenAI)
			upstream.call = func(*http.Request, int64) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"task-ark","status":"queued"}`))}, nil
			}
			c, w := grokMediaSlotContext(context.Background(), true)
			key, _ := middleware.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":"doubao-seedance","content":[{"type":"text","text":"waves"}]}`))
			h.SeedanceTasks(c)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			for i := range accounts {
				if accounts[i].ID != bindings.owner {
					continue
				}
				switch scenario {
				case "disabled":
					accounts[i].Schedulable = false
				case "capability revoked":
					accounts[i].Credentials["openai_capabilities"] = map[string]bool{"seedance": false}
				case "platform changed":
					accounts[i].Platform = service.PlatformGrok
				case "shadow":
					id := int64(99)
					accounts[i].ParentAccountID = &id
				}
			}
			before, writes := upstream.calls, bindings.writes
			for _, method := range []string{http.MethodGet, http.MethodDelete} {
				c, w = grokMediaSlotContext(context.Background(), false)
				key, _ = middleware.GetAPIKeyFromContext(c)
				key.Group.Platform = service.PlatformOpenAI
				c.Request = httptest.NewRequest(method, "/api/v3/contents/generations/tasks/task-ark", nil)
				c.Params = gin.Params{{Key: "task_id", Value: "task-ark"}}
				h.SeedanceTasks(c)
				require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
				require.Equal(t, before, upstream.calls)
				require.Equal(t, writes, bindings.writes)
				slots.assertReleased(t)
			}
		})
	}
}

func TestSeedanceHandlerFirstSuccessfulPollRecordsUsageOnce(t *testing.T) {
	var accounts []service.Account
	h, slots, bindings, upstream := newGrokMediaSlotHandlerConfigured(t, false, false, func(current []service.Account) { accounts = current }, service.PlatformOpenAI)
	logs := &openAIHandlerUsageLogRepoStub{}
	repo := grokMediaSlotRepo{openAIImagesFailoverAccountRepo: openAIImagesFailoverAccountRepo{accounts: accounts}}
	h.gatewayService = service.NewOpenAIGatewayService(repo, logs, nil, nil, nil, nil, bindings, h.cfg, nil, service.NewConcurrencyService(slots), service.NewBillingService(h.cfg, nil), nil, nil, upstream, &service.DeferredService{}, nil, nil, nil, nil)
	// Without a worker pool the handler executes usage recording synchronously.
	require.Nil(t, h.usageRecordWorkerPool)
	h.cfg.Gateway.ImageConcurrency = config.ImageConcurrencyConfig{Enabled: true, MaxConcurrentRequests: 1, OverflowMode: config.ImageConcurrencyOverflowModeReject}
	var owner int64
	upstream.call = func(req *http.Request, id int64) (*http.Response, error) {
		body := `{"id":"task-billing","status":"succeeded","usage":{"completion_tokens":12345}}`
		if req.Method == http.MethodPost {
			owner = id
			h.imageLimiter.mu.Lock()
			active := h.imageLimiter.active
			h.imageLimiter.mu.Unlock()
			require.Equal(t, 1, active, "creation must hold an image slot while forwarding")
			body = `{"id":"task-billing","status":"queued"}`
		} else {
			require.Equal(t, http.MethodGet, req.Method)
			require.Equal(t, owner, id)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	request := func(method string) {
		c, w := grokMediaSlotContext(context.Background(), method == http.MethodPost)
		key, _ := middleware.GetAPIKeyFromContext(c)
		key.Group.Platform = service.PlatformOpenAI
		body := ""
		if method == http.MethodPost {
			body = `{"model":"doubao-seedance","content":[{"type":"text","text":"waves"}]}`
		}
		path := "/api/v3/contents/generations/tasks"
		if method != http.MethodPost {
			path += "/task-billing"
		}
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Params = gin.Params{{Key: "task_id", Value: "task-billing"}}
		h.SeedanceTasks(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		slots.assertReleased(t)
		h.imageLimiter.mu.Lock()
		active, waiting := h.imageLimiter.active, h.imageLimiter.waiting
		h.imageLimiter.mu.Unlock()
		require.Zero(t, active)
		require.Zero(t, waiting)
	}
	request(http.MethodPost)
	require.Len(t, bindings.pending, 1)
	require.Empty(t, bindings.billed)
	require.Zero(t, logs.snapshot().calls)
	request(http.MethodGet)
	require.Len(t, bindings.billed, 1, "first successful HTTP poll must claim completion billing")
	snapshot := logs.snapshot()
	require.Equal(t, 1, snapshot.calls, "first successful HTTP poll must persist usage")
	require.NotNil(t, snapshot.lastLog)
	require.Equal(t, service.StableGrokVideoBillingRequestID("seedance:task-billing"), snapshot.lastLog.RequestID)
	require.Equal(t, 12345, snapshot.lastLog.OutputTokens)
	require.Equal(t, int64(20), snapshot.lastLog.APIKeyID)
	require.Equal(t, owner, snapshot.lastLog.AccountID)
	for range 20 {
		request(http.MethodGet)
		require.Len(t, bindings.billed, 1)
		require.Equal(t, 1, logs.snapshot().calls)
	}
	require.Equal(t, 22, upstream.calls)
}

func TestSeedanceHandlerLifecycleAndOwnership(t *testing.T) {
	h, slots, bindings, upstream := newGrokMediaSlotHandler(t, false, false, service.PlatformOpenAI)
	var owner int64
	upstream.call = func(req *http.Request, id int64) (*http.Response, error) {
		body := `{"id":"task-ark","status":"queued"}`
		if req.Method == http.MethodPost {
			owner = id
			require.Equal(t, "/api/v3/contents/generations/tasks", req.URL.Path)
		} else {
			require.Equal(t, owner, id)
			require.Equal(t, "/api/v3/contents/generations/tasks/task-ark", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	newContext := func(method string) (*gin.Context, *httptest.ResponseRecorder) {
		c, w := grokMediaSlotContext(context.Background(), method == http.MethodPost)
		key, _ := middleware.GetAPIKeyFromContext(c)
		key.Group.Platform = service.PlatformOpenAI
		body := ""
		if method == http.MethodPost {
			body = `{"model":"doubao-seedance","content":[{"type":"text","text":"waves"}]}`
		}
		c.Request = httptest.NewRequest(method, "/api/v3/contents/generations/tasks", strings.NewReader(body))
		c.Params = gin.Params{{Key: "task_id", Value: "task-ark"}}
		return c, w
	}
	c, w := newContext(http.MethodPost)
	h.SeedanceTasks(c)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Positive(t, owner)
	require.Len(t, bindings.pending, 1)
	slots.assertReleased(t)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		c, w = newContext(method)
		h.SeedanceTasks(c)
		require.Equal(t, 200, w.Code, w.Body.String())
		slots.assertReleased(t)
	}
	for _, other := range []string{"user", "key", "group", "task", "provider"} {
		c, w = newContext(http.MethodGet)
		key, _ := middleware.GetAPIKeyFromContext(c)
		switch other {
		case "user":
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11, Concurrency: 5})
		case "key":
			key.ID = 21
		case "group":
			group := int64(25)
			key.GroupID = &group
		case "task":
			c.Params = gin.Params{{Key: "task_id", Value: "other"}}
		case "provider":
			c.Params = gin.Params{{Key: "request_id", Value: "task-ark"}}
		}
		before := upstream.calls
		if other == "provider" {
			h.GrokVideoStatus(c)
		} else {
			h.SeedanceTasks(c)
		}
		require.Equal(t, 404, w.Code, other+": "+w.Body.String())
		require.Equal(t, before, upstream.calls)
		slots.assertReleased(t)
	}
	c, _ = newContext(http.MethodGet)
	key, _ := middleware.GetAPIKeyFromContext(c)
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	result := &service.OpenAIForwardResult{Usage: service.OpenAIUsage{OutputTokens: 12345}, ResponseID: "seedance:task-ark"}
	for i := range 20 {
		billed := prepareSeedanceCompletionBilling(context.Background(), h, key, subject, result.ResponseID, result)
		if i == 0 {
			require.NotNil(t, billed)
			require.Equal(t, "doubao-seedance", billed.BillingModel)
			require.Equal(t, 12345, billed.Usage.OutputTokens)
			require.Zero(t, billed.VideoCount)
		} else {
			require.Nil(t, billed)
		}
	}
	require.Len(t, bindings.billed, 1)
	upstream.call = func(req *http.Request, id int64) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, owner, id)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"task-ark","status":"succeeded","usage":{"completion_tokens":12345}}`))}, nil
	}
	before := upstream.calls
	for range 20 {
		c, w = newContext(http.MethodGet)
		h.SeedanceTasks(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Len(t, bindings.billed, 1)
		slots.assertReleased(t)
	}
	require.Equal(t, before+20, upstream.calls)
}
