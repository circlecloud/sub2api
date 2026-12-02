package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *AccountHandler) SetIntelligenceService(s *service.OpenAIIntelligenceService) {
	h.intelligenceService = s
}

func intelligenceAccountID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_account_id"})
		return 0, false
	}
	if len(c.Request.URL.Query()) != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return 0, false
	}
	return id, true
}

// TestIntelligence starts service-owned work and then observes it. HTTP lifetime
// controls observation only; cancelling paid work requires the explicit endpoint.
func (h *AccountHandler) TestIntelligence(c *gin.Context) {
	id, ok := intelligenceAccountID(c)
	if !ok {
		return
	}
	var request struct {
		RequestModel  string `json:"request_model"`
		UpstreamModel string `json:"upstream_model,omitempty"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF || strings.TrimSpace(request.RequestModel) == "" || len(request.RequestModel) > 256 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	task, reason := h.intelligenceService.StartManualTask(c.Request.Context(), id, request.RequestModel, request.UpstreamModel)
	if task == nil {
		write := intelligenceSSEWriter(c)
		// Keep the original rejection contract for clients using the POST entrypoint.
		if reason != "busy" && reason != "concurrency_full" {
			_ = write("result", service.IntelligenceManualResult{Reason: reason})
		}
		_ = write("done", service.IntelligenceManualResult{Reason: reason})
		return
	}
	h.observeIntelligence(c, id, task)
}

// IntelligenceTaskEvents is read-only, including when a task has expired.
func (h *AccountHandler) IntelligenceTaskEvents(c *gin.Context) {
	id, ok := intelligenceAccountID(c)
	if !ok {
		return
	}
	task, err := h.intelligenceService.IntelligenceTask(c.Request.Context(), id, c.Param("task_id"))
	if err != nil {
		intelligenceTaskError(c, err)
		return
	}
	h.observeIntelligence(c, id, task)
}
func (h *AccountHandler) CancelIntelligenceTask(c *gin.Context) {
	id, ok := intelligenceAccountID(c)
	if !ok {
		return
	}
	if err := h.intelligenceService.CancelIntelligenceTask(c.Request.Context(), id, c.Param("task_id")); err != nil {
		intelligenceTaskError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"cancelled": true})
}
func intelligenceTaskError(c *gin.Context, err error) {
	status := http.StatusServiceUnavailable
	if errors.Is(err, service.ErrIntelligenceTaskNotFound) {
		status = http.StatusNotFound
	}
	if errors.Is(err, service.ErrIntelligenceObservers) {
		status = http.StatusTooManyRequests
	}
	if errors.Is(err, service.ErrIntelligenceExecution) {
		status = http.StatusGone
	}
	c.JSON(status, gin.H{"error": err.Error()})
}
func intelligenceSSEWriter(c *gin.Context) func(string, any) error {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	// Gin's writer is a wrapper; its underlying writer implements ResponseController
	// deadlines and Flush. Use it directly so stalled clients are actually bounded.
	writer := http.ResponseWriter(c.Writer)
	for {
		wrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		writer = wrapper.Unwrap()
	}
	controller := http.NewResponseController(writer)
	return func(event string, data any) error {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		frame := fmt.Sprintf("event: %s\ndata: %s\n\n", event, raw)
		if event == "" {
			frame = ": heartbeat\n\n"
		}
		if _, err = io.WriteString(c.Writer, frame); err != nil {
			return err
		}
		return controller.Flush()
	}
}
func (h *AccountHandler) observeIntelligence(c *gin.Context, accountID int64, initial *service.IntelligenceTaskSnapshot) {
	release, err := h.intelligenceService.ObserveIntelligenceTask(initial.TaskID)
	if err != nil {
		intelligenceTaskError(c, err)
		return
	}
	defer release()
	write := intelligenceSSEWriter(c)
	task := initial
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var version uint64
	expiredStatus, expiredReason := "", ""
	lastWrite := time.Now()
	for {
		periodReference := task.SnapshotExpired && initial.LinkedGroupID != "" && task.LinkedGroupID == initial.LinkedGroupID && task.TaskID == initial.TaskID && task.AccountID == accountID && task.RequestModel == initial.RequestModel && task.UpstreamModel == initial.UpstreamModel && task.Source == initial.Source
		if task.Version > version || periodReference && (task.Status != expiredStatus || task.Reason != expiredReason) {
			if write("snapshot", task) != nil {
				return
			}
			if task.Version > version {
				version = task.Version
			}
			if periodReference {
				expiredStatus, expiredReason = task.Status, task.Reason
			}
			lastWrite = time.Now()
		} else if time.Since(lastWrite) >= 10*time.Second {
			if write("", nil) != nil {
				return
			}
			lastWrite = time.Now()
		}
		if (task.Version >= version || periodReference) && task.Status != "running" {
			if task.Result != nil {
				_ = write("done", task.Result)
			} else {
				_ = write("done", service.IntelligenceManualResult{Saved: task.Saved, Reason: task.Reason})
			}
			return
		}
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
		}
		task, err = h.intelligenceService.IntelligenceTask(c.Request.Context(), accountID, initial.TaskID)
		if err != nil {
			if errors.Is(err, service.ErrIntelligenceTaskNotFound) {
				err = service.ErrIntelligenceObservation
			}
			_ = write("observation_error", gin.H{"reason": err.Error()})
			return
		}
	}
}
