package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const openAIWebTaskTestPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

type handlerLegacyAuditEngine struct {
	mu       sync.Mutex
	requests []securityaudit.Request
}

func (e *handlerLegacyAuditEngine) Check(_ context.Context, req securityaudit.Request) (*securityaudit.LegacyDecision, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, req.Clone())
	return &securityaudit.LegacyDecision{Allowed: true, StatusCode: http.StatusOK, Action: "allow"}, nil
}

func (e *handlerLegacyAuditEngine) snapshot() []securityaudit.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	requests := make([]securityaudit.Request, len(e.requests))
	copy(requests, e.requests)
	return requests
}

func openAIWebTaskImageCanaryBase64(t *testing.T) string {
	t.Helper()
	image, err := base64.StdEncoding.DecodeString(openAIWebTaskTestPNGBase64)
	require.NoError(t, err)
	image = append(image, bytes.Repeat([]byte("OPENAI_WEB_IMAGE_CANARY"), 256)...)
	return base64.StdEncoding.EncodeToString(image)
}

func TestOpenAIWebTaskHandlersReturnQueuedViewAndClientTaskIDIsIdempotent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)

	release := make(chan struct{})
	var releaseOnce sync.Once
	restore := service.SetOpenAIEditableFileTaskRunnerForTesting(func(ctx context.Context, gateway *service.OpenAIGatewayService, dataDir string, task service.EditableFileTask, input service.OpenAIEditableFileGenerationInput) {
		<-release
		task.Status = service.EditableFileTaskStatusSuccess
		task.Result = &service.EditableFileTaskResult{
			ConversationID: "conv-handler",
			PrimaryURL:     "/files/ppt/" + task.ID + "/result.pptx",
			ZipURL:         "/files/ppt/" + task.ID + "/result.zip",
		}
		task.UpdatedAt = time.Now().UTC()
		require.NoError(t, service.NewEditableFileTaskStore(dataDir).Upsert(context.Background(), task))
	})
	defer restore()
	defer releaseOnce.Do(func() { close(release) })

	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	first := performOpenAIWebTaskHandlerRequest(t, h.PPTGenerations, http.MethodPost, "/v1/ppt/generations", `{"prompt":"make a deck","client_task_id":"client-1"}`, 123)
	require.Equal(t, http.StatusOK, first.Code)
	firstBody := first.Body.String()
	firstID := gjson.Get(firstBody, "id").String()
	require.NotEmpty(t, firstID)
	require.Equal(t, firstID, gjson.Get(firstBody, "taskId").String())
	require.Equal(t, "ppt", gjson.Get(firstBody, "kind").String())
	require.Contains(t, []string{"queued", "running"}, gjson.Get(firstBody, "status").String())
	require.True(t, gjson.Get(firstBody, "created_at").Exists())
	require.True(t, gjson.Get(firstBody, "updated_at").Exists())
	require.True(t, gjson.Get(firstBody, "elapsed_seconds").Exists())
	require.False(t, gjson.Get(firstBody, "result").Exists())

	second := performOpenAIWebTaskHandlerRequest(t, h.PPTGenerations, http.MethodPost, "/v1/ppt/generations", `{"prompt":"make a deck again","client_task_id":"client-1"}`, 123)
	require.Equal(t, http.StatusOK, second.Code)
	require.Equal(t, firstID, gjson.Get(second.Body.String(), "id").String())

	releaseOnce.Do(func() { close(release) })
	completed := waitHandlerEditableTaskStatus(t, dataDir, "api_key:123", firstID, service.EditableFileTaskStatusSuccess)
	require.Equal(t, "conv-handler", completed.Result.ConversationID)
}

func TestOpenAIWebTaskHandlerReturnsErrorTaskViewAfterRunnerFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)

	restore := service.SetOpenAIEditableFileTaskRunnerForTesting(func(ctx context.Context, gateway *service.OpenAIGatewayService, dataDir string, task service.EditableFileTask, input service.OpenAIEditableFileGenerationInput) {
		task.Status = service.EditableFileTaskStatusError
		task.Error = "mock runner failed"
		task.UpdatedAt = time.Now().UTC()
		require.NoError(t, service.NewEditableFileTaskStore(dataDir).Upsert(context.Background(), task))
	})
	defer restore()

	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	body, err := json.Marshal(map[string]any{
		"prompt":          "make a psd",
		"base64_images":   []string{openAIWebTaskImageCanaryBase64(t)},
		"client_task_id": "client-psd",
	})
	require.NoError(t, err)
	resp := performOpenAIWebTaskHandlerRequest(t, h.PSDGenerations, http.MethodPost, "/v1/psd/generations", string(body), 123)
	require.Equal(t, http.StatusOK, resp.Code)
	id := gjson.Get(resp.Body.String(), "id").String()
	require.NotEmpty(t, id)
	require.Equal(t, "psd", gjson.Get(resp.Body.String(), "kind").String())
	require.Contains(t, []string{"queued", "running", "error"}, gjson.Get(resp.Body.String(), "status").String())

	failed := waitHandlerEditableTaskStatus(t, dataDir, "api_key:123", id, service.EditableFileTaskStatusError)
	require.Contains(t, failed.Error, "mock runner failed")
}

func TestOpenAIWebTaskPromptGuardsBlockBeforeDispatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	image := openAIWebTaskImageCanaryBase64(t)

	tests := []struct {
		name string
		run  func(*OpenAIGatewayHandler) gin.HandlerFunc
		path string
		body string
		want string
	}{
		{name: "search", run: func(h *OpenAIGatewayHandler) gin.HandlerFunc { return h.Search }, path: "/v1/search", body: `{"input":"blocked search"}`, want: "blocked search"},
		{name: "ppt", run: func(h *OpenAIGatewayHandler) gin.HandlerFunc { return h.PPTGenerations }, path: "/v1/ppt/generations", body: `{"prompt":"blocked deck"}`, want: "blocked deck"},
		{name: "psd", run: func(h *OpenAIGatewayHandler) gin.HandlerFunc { return h.PSDGenerations }, path: "/v1/psd/generations", body: `{"input":"blocked psd","base64_images":[` + strconv.Quote(image) + `]}`, want: "blocked psd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := blockingHandlerPromptEngine()
			h := &OpenAIGatewayHandler{
				gatewayService:           &service.OpenAIGatewayService{},
				securityAuditCoordinator: securityaudit.NewCoordinator(nil, engine),
			}

			resp := performOpenAIWebTaskHandlerRequest(t, tt.run(h), http.MethodPost, tt.path, tt.body, 123)

			require.Equal(t, http.StatusForbidden, resp.Code)
			evaluated, enqueued, requests := engine.snapshot()
			require.Equal(t, 1, evaluated)
			require.Zero(t, enqueued)
			require.Len(t, requests, 1)
			require.Equal(t, service.ContentModerationProtocolOpenAIWebTask, requests[0].Protocol)
			require.JSONEq(t, `{"prompt":`+strconv.Quote(tt.want)+`}`, string(requests[0].Body))
		})
	}
}

func TestOpenAIWebEditableFileAuditSeparatesPromptAndLegacyImageBodies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	imageCanary := openAIWebTaskImageCanaryBase64(t)
	for _, tt := range []struct {
		name string
		run  func(*OpenAIGatewayHandler) gin.HandlerFunc
		path string
	}{
		{name: "ppt", run: func(h *OpenAIGatewayHandler) gin.HandlerFunc { return h.PPTGenerations }, path: "/v1/ppt/generations"},
		{name: "psd", run: func(h *OpenAIGatewayHandler) gin.HandlerFunc { return h.PSDGenerations }, path: "/v1/psd/generations"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"prompt": "review quarterly deck", "base64_images": []string{imageCanary}})
			require.NoError(t, err)
			legacy := &handlerLegacyAuditEngine{}
			prompt := blockingHandlerPromptEngine()
			h := &OpenAIGatewayHandler{
				gatewayService:           &service.OpenAIGatewayService{},
				securityAuditCoordinator: securityaudit.NewCoordinator(legacy, prompt),
			}

			resp := performOpenAIWebTaskHandlerRequest(t, tt.run(h), http.MethodPost, tt.path, string(body), 123)

			require.Equal(t, http.StatusForbidden, resp.Code)
			_, _, promptRequests := prompt.snapshot()
			require.Len(t, promptRequests, 1)
			require.JSONEq(t, `{"prompt":"review quarterly deck"}`, string(promptRequests[0].Body))
			require.Empty(t, promptRequests[0].LegacyModerationBody)
			require.NotContains(t, string(promptRequests[0].Body), imageCanary)
			snapshot, err := securityaudit.ExtractPromptSnapshot(promptRequests[0])
			require.NoError(t, err)
			require.NotContains(t, snapshot.ScanText, imageCanary)
			require.NotContains(t, snapshot.FullPrompt, imageCanary)

			legacyRequests := legacy.snapshot()
			require.Len(t, legacyRequests, 1)
			require.JSONEq(t, `{"prompt":"review quarterly deck"}`, string(legacyRequests[0].Body))
			require.NotEmpty(t, legacyRequests[0].LegacyModerationBody)
			moderationInput := service.ExtractContentModerationInput(service.ContentModerationProtocolOpenAIWebTask, legacyRequests[0].LegacyModerationBody)
			require.Equal(t, "review quarterly deck", moderationInput.Text)
			require.Equal(t, []string{"data:image/png;base64," + imageCanary}, moderationInput.Images)
		})
	}
}

func TestOpenAIWebSearchAuditRemainsPromptOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	legacy := &handlerLegacyAuditEngine{}
	prompt := blockingHandlerPromptEngine()
	h := &OpenAIGatewayHandler{
		gatewayService:           &service.OpenAIGatewayService{},
		securityAuditCoordinator: securityaudit.NewCoordinator(legacy, prompt),
	}

	resp := performOpenAIWebTaskHandlerRequest(t, h.Search, http.MethodPost, "/v1/search", `{"query":"search regression"}`, 123)

	require.Equal(t, http.StatusForbidden, resp.Code)
	_, _, promptRequests := prompt.snapshot()
	require.Len(t, promptRequests, 1)
	require.JSONEq(t, `{"prompt":"search regression"}`, string(promptRequests[0].Body))
	require.Empty(t, promptRequests[0].LegacyModerationBody)
	legacyRequests := legacy.snapshot()
	require.Len(t, legacyRequests, 1)
	require.JSONEq(t, `{"prompt":"search regression"}`, string(legacyRequests[0].Body))
	require.Empty(t, legacyRequests[0].LegacyModerationBody)
	moderationInput := service.ExtractContentModerationInput(service.ContentModerationProtocolOpenAIWebTask, legacyRequests[0].Body)
	require.Equal(t, "search regression", moderationInput.Text)
	require.Empty(t, moderationInput.Images)
}

func TestOpenAIWebTaskListFiltersByOwnerAndReportsMissingIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	store := service.NewEditableFileTaskStore(dataDir)
	require.NoError(t, store.Upsert(context.Background(), service.EditableFileTask{ID: "task-owner-123", OwnerID: "api_key:123", Kind: service.EditableFileTaskKindPPT, Status: service.EditableFileTaskStatusSuccess}))
	require.NoError(t, store.Upsert(context.Background(), service.EditableFileTask{ID: "task-owner-456", OwnerID: "api_key:456", Kind: service.EditableFileTaskKindPPT, Status: service.EditableFileTaskStatusSuccess}))

	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	resp := performOpenAIWebTaskHandlerRequest(t, h.EditableFileTasks, http.MethodGet, "/v1/editable-file-tasks?ids=task-owner-123,task-owner-456,missing-task", "", 123)
	require.Equal(t, http.StatusOK, resp.Code)

	body := resp.Body.String()
	require.Equal(t, "list", gjson.Get(body, "object").String())
	require.Equal(t, "task-owner-123", gjson.Get(body, "data.0.id").String())
	require.Len(t, gjson.Get(body, "data").Array(), 1)
	missing := make([]string, 0)
	for _, item := range gjson.Get(body, "missing_ids").Array() {
		missing = append(missing, item.String())
	}
	require.ElementsMatch(t, []string{"task-owner-456", "missing-task"}, missing)
}

func performOpenAIWebTaskHandlerRequest(t *testing.T, handler gin.HandlerFunc, method, path, body string, apiKeyID int64) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	if body == "" {
		c.Request = httptest.NewRequest(method, path, nil)
	} else {
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
	}
	groupID := int64(1)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: apiKeyID, UserID: 321, GroupID: &groupID, Group: &service.Group{Platform: service.PlatformOpenAI}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 321})
	handler(c)
	return w
}

func waitHandlerEditableTaskStatus(t *testing.T, dataDir, ownerID, taskID string, status service.EditableFileTaskStatus) service.EditableFileTask {
	t.Helper()
	var found service.EditableFileTask
	require.Eventually(t, func() bool {
		tasks, _, err := service.NewEditableFileTaskStore(dataDir).ListByOwner(context.Background(), ownerID, []string{taskID})
		if err != nil || len(tasks) != 1 {
			return false
		}
		found = tasks[0]
		return found.Status == status
	}, time.Second, 10*time.Millisecond)
	return found
}

func decodeOpenAIWebTaskHandlerJSON(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	return out
}
