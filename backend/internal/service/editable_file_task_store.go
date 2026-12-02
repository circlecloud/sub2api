package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type EditableFileTaskKind string

const (
	EditableFileTaskKindPPT EditableFileTaskKind = "ppt"
	EditableFileTaskKindPSD EditableFileTaskKind = "psd"
)

type EditableFileTaskStatus string

const (
	EditableFileTaskStatusQueued  EditableFileTaskStatus = "queued"
	EditableFileTaskStatusRunning EditableFileTaskStatus = "running"
	EditableFileTaskStatusSuccess EditableFileTaskStatus = "success"
	EditableFileTaskStatusError   EditableFileTaskStatus = "error"

	// Backward-compatible aliases for the initial task prototype.
	EditableFileTaskStatusCompleted EditableFileTaskStatus = EditableFileTaskStatusSuccess
	EditableFileTaskStatusFailed    EditableFileTaskStatus = EditableFileTaskStatusError
)

const editableFileTaskInterruptedByRestartMessage = "服务已重启，未完成的任务已中断"

type EditableFileTaskResult struct {
	ConversationID string `json:"conversation_id,omitempty"`
	PrimaryURL     string `json:"primary_url,omitempty"`
	ZipURL         string `json:"zip_url,omitempty"`
}

type EditableFileTask struct {
	ID             string                  `json:"id"`
	TaskID         string                  `json:"taskId,omitempty"`
	Object         string                  `json:"object,omitempty"`
	OwnerID        string                  `json:"owner_id,omitempty"`
	ClientTaskID   string                  `json:"client_task_id,omitempty"`
	Kind           EditableFileTaskKind    `json:"kind"`
	Status         EditableFileTaskStatus  `json:"status"`
	Result         *EditableFileTaskResult `json:"result,omitempty"`
	Error          string                  `json:"error,omitempty"`
	Metadata       map[string]any          `json:"metadata,omitempty"`
	CreatedAt      time.Time               `json:"created_at"`
	UpdatedAt      time.Time               `json:"updated_at"`
	ElapsedSeconds float64                 `json:"elapsed_seconds"`

	// Legacy prototype fields. New responses use Result.PrimaryURL/ZipURL.
	FilePath string `json:"file_path,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type EditableFileTaskPublicView struct {
	ID             string                  `json:"id"`
	TaskID         string                  `json:"taskId"`
	Object         string                  `json:"object,omitempty"`
	Kind           EditableFileTaskKind    `json:"kind"`
	Status         EditableFileTaskStatus  `json:"status"`
	CreatedAt      time.Time               `json:"created_at"`
	UpdatedAt      time.Time               `json:"updated_at"`
	ElapsedSeconds float64                 `json:"elapsed_seconds"`
	Result         *EditableFileTaskResult `json:"result,omitempty"`
	Error          string                  `json:"error,omitempty"`
}

type EditableFileTaskStore struct {
	path string
	mu   sync.Mutex
}

var (
	editableFileTaskStoreRecoveryMu sync.Mutex
	editableFileTaskStoreRecovered  = map[string]struct{}{}
)

func resetEditableFileTaskStoreRecoveryForTest() {
	editableFileTaskStoreRecoveryMu.Lock()
	defer editableFileTaskStoreRecoveryMu.Unlock()
	editableFileTaskStoreRecovered = map[string]struct{}{}
}

func NewEditableFileTaskStore(dataDir string) *EditableFileTaskStore {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		dataDir = "."
	}
	store := &EditableFileTaskStore{path: filepath.Join(dataDir, "editable_file_tasks.json")}
	_ = store.recoverInterruptedTasksIfNeeded(context.Background())
	return store
}

func (s *EditableFileTaskStore) List(ctx context.Context) ([]EditableFileTask, error) {
	if s == nil {
		return nil, errors.New("editable file task store is nil")
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := s.recoverInterruptedTasksIfNeeded(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked()
}

func (s *EditableFileTaskStore) ListByOwner(ctx context.Context, ownerID string, ids []string) ([]EditableFileTask, []string, error) {
	if s == nil {
		return nil, nil, errors.New("editable file task store is nil")
	}
	if err := ctxErr(ctx); err != nil {
		return nil, nil, err
	}
	if err := s.recoverInterruptedTasksIfNeeded(ctx); err != nil {
		return nil, nil, err
	}
	ownerID = strings.TrimSpace(ownerID)
	requestedIDs := normalizeEditableFileTaskIDs(ids)

	s.mu.Lock()
	defer s.mu.Unlock()
	tasks, err := s.readLocked()
	if err != nil {
		return nil, nil, err
	}
	if len(requestedIDs) == 0 {
		out := make([]EditableFileTask, 0, len(tasks))
		for _, task := range tasks {
			if strings.TrimSpace(task.OwnerID) == ownerID {
				out = append(out, task)
			}
		}
		sortEditableFileTasks(out)
		return out, nil, nil
	}

	byID := make(map[string]EditableFileTask, len(tasks))
	for _, task := range tasks {
		if strings.TrimSpace(task.OwnerID) == ownerID {
			byID[task.ID] = task
		}
	}
	out := make([]EditableFileTask, 0, len(requestedIDs))
	missing := make([]string, 0)
	for _, id := range requestedIDs {
		if task, ok := byID[id]; ok {
			out = append(out, task)
			continue
		}
		missing = append(missing, id)
	}
	return out, missing, nil
}

func (s *EditableFileTaskStore) CreateOrGetByClientTaskID(ctx context.Context, task EditableFileTask) (EditableFileTask, bool, error) {
	if s == nil {
		return EditableFileTask{}, false, errors.New("editable file task store is nil")
	}
	if err := ctxErr(ctx); err != nil {
		return EditableFileTask{}, false, err
	}
	if err := s.recoverInterruptedTasksIfNeeded(ctx); err != nil {
		return EditableFileTask{}, false, err
	}

	now := time.Now().UTC()
	task = normalizeEditableFileTaskForStorage(task, now)
	if strings.TrimSpace(task.ID) == "" {
		task.ID = uuid.NewString()
	}
	task.TaskID = task.ID

	s.mu.Lock()
	defer s.mu.Unlock()
	tasks, err := s.readLocked()
	if err != nil {
		return EditableFileTask{}, false, err
	}
	if task.ClientTaskID != "" {
		for _, existing := range tasks {
			if strings.TrimSpace(existing.OwnerID) == task.OwnerID && existing.Kind == task.Kind && strings.TrimSpace(existing.ClientTaskID) == task.ClientTaskID {
				return existing, true, nil
			}
		}
	}
	tasks = append(tasks, task)
	sortEditableFileTasks(tasks)
	if err := s.writeLocked(tasks); err != nil {
		return EditableFileTask{}, false, err
	}
	return task, false, nil
}

func (s *EditableFileTaskStore) Upsert(ctx context.Context, task EditableFileTask) error {
	if s == nil {
		return errors.New("editable file task store is nil")
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := s.recoverInterruptedTasksIfNeeded(ctx); err != nil {
		return err
	}

	task.ID = strings.TrimSpace(task.ID)
	if task.ID == "" {
		return errors.New("editable file task id is required")
	}
	task = normalizeEditableFileTaskForStorage(task, time.Now().UTC())

	s.mu.Lock()
	defer s.mu.Unlock()
	tasks, err := s.readLocked()
	if err != nil {
		return err
	}
	replaced := false
	for i := range tasks {
		if tasks[i].ID == task.ID {
			if task.CreatedAt.IsZero() {
				task.CreatedAt = tasks[i].CreatedAt
			}
			tasks[i] = normalizeEditableFileTaskForStorage(task, time.Now().UTC())
			replaced = true
			break
		}
	}
	if !replaced {
		tasks = append(tasks, task)
	}
	sortEditableFileTasks(tasks)
	return s.writeLocked(tasks)
}

func (s *EditableFileTaskStore) recoverInterruptedTasksIfNeeded(ctx context.Context) error {
	if s == nil {
		return errors.New("editable file task store is nil")
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	key := filepath.Clean(s.path)
	editableFileTaskStoreRecoveryMu.Lock()
	if _, ok := editableFileTaskStoreRecovered[key]; ok {
		editableFileTaskStoreRecoveryMu.Unlock()
		return nil
	}
	editableFileTaskStoreRecovered[key] = struct{}{}
	editableFileTaskStoreRecoveryMu.Unlock()

	if err := s.recoverInterruptedTasks(ctx); err != nil {
		editableFileTaskStoreRecoveryMu.Lock()
		delete(editableFileTaskStoreRecovered, key)
		editableFileTaskStoreRecoveryMu.Unlock()
		return err
	}
	return nil
}

func (s *EditableFileTaskStore) recoverInterruptedTasks(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tasks, err := s.readLocked()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	changed := false
	for i := range tasks {
		status := normalizeEditableFileTaskStatus(tasks[i].Status)
		if status != EditableFileTaskStatusQueued && status != EditableFileTaskStatusRunning {
			continue
		}
		tasks[i].Status = EditableFileTaskStatusError
		tasks[i].Error = editableFileTaskInterruptedByRestartMessage
		tasks[i].UpdatedAt = now
		tasks[i].ElapsedSeconds = elapsedEditableFileTaskSeconds(tasks[i])
		changed = true
	}
	if !changed {
		return nil
	}
	sortEditableFileTasks(tasks)
	return s.writeLocked(tasks)
}

func (s *EditableFileTaskStore) readLocked() ([]EditableFileTask, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return []EditableFileTask{}, nil
		}
		return nil, fmt.Errorf("read editable file tasks: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return []EditableFileTask{}, nil
	}
	var tasks []EditableFileTask
	if err := json.Unmarshal(data, &tasks); err != nil {
		return nil, fmt.Errorf("parse editable file tasks: %w", err)
	}
	now := time.Now().UTC()
	for i := range tasks {
		tasks[i] = normalizeEditableFileTaskForStorage(tasks[i], now)
	}
	sortEditableFileTasks(tasks)
	return tasks, nil
}

func (s *EditableFileTaskStore) writeLocked(tasks []EditableFileTask) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("create editable file task store directory: %w", err)
	}
	now := time.Now().UTC()
	for i := range tasks {
		tasks[i] = normalizeEditableFileTaskForStorage(tasks[i], now)
	}
	data, err := json.MarshalIndent(tasks, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal editable file tasks: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(s.path, data, 0o644); err != nil {
		return fmt.Errorf("write editable file tasks: %w", err)
	}
	return nil
}

func normalizeEditableFileTaskForStorage(task EditableFileTask, now time.Time) EditableFileTask {
	task.ID = strings.TrimSpace(task.ID)
	if task.TaskID == "" {
		task.TaskID = task.ID
	}
	if task.Object == "" {
		task.Object = "editable_file_task"
	}
	task.OwnerID = strings.TrimSpace(task.OwnerID)
	task.ClientTaskID = strings.TrimSpace(task.ClientTaskID)
	task.Status = normalizeEditableFileTaskStatus(task.Status)
	if task.Status == "" {
		task.Status = EditableFileTaskStatusQueued
	}
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = now
	}
	if task.Result == nil && strings.TrimSpace(task.FilePath) != "" {
		task.Result = &EditableFileTaskResult{PrimaryURL: "/files/" + strings.TrimPrefix(filepath.ToSlash(task.FilePath), "/")}
	}
	task.ElapsedSeconds = elapsedEditableFileTaskSeconds(task)
	return task
}

func normalizeEditableFileTaskStatus(status EditableFileTaskStatus) EditableFileTaskStatus {
	switch EditableFileTaskStatus(strings.ToLower(strings.TrimSpace(string(status)))) {
	case EditableFileTaskStatusQueued:
		return EditableFileTaskStatusQueued
	case EditableFileTaskStatusRunning:
		return EditableFileTaskStatusRunning
	case EditableFileTaskStatusSuccess, "completed":
		return EditableFileTaskStatusSuccess
	case EditableFileTaskStatusError, "failed":
		return EditableFileTaskStatusError
	default:
		return ""
	}
}

func elapsedEditableFileTaskSeconds(task EditableFileTask) float64 {
	if task.CreatedAt.IsZero() || task.UpdatedAt.IsZero() {
		return 0
	}
	elapsed := task.UpdatedAt.Sub(task.CreatedAt).Seconds()
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

func NewEditableFileTaskPublicView(task EditableFileTask) EditableFileTaskPublicView {
	task = normalizeEditableFileTaskForStorage(task, time.Now().UTC())
	view := EditableFileTaskPublicView{
		ID:             task.ID,
		TaskID:         task.TaskID,
		Object:         task.Object,
		Kind:           task.Kind,
		Status:         task.Status,
		CreatedAt:      task.CreatedAt,
		UpdatedAt:      task.UpdatedAt,
		ElapsedSeconds: elapsedEditableFileTaskSeconds(task),
	}
	if task.Result != nil && task.Status == EditableFileTaskStatusSuccess {
		result := *task.Result
		view.Result = &result
	}
	if task.Error != "" && task.Status == EditableFileTaskStatusError {
		view.Error = task.Error
	}
	return view
}

func NewEditableFileTaskPublicViews(tasks []EditableFileTask) []EditableFileTaskPublicView {
	out := make([]EditableFileTaskPublicView, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, NewEditableFileTaskPublicView(task))
	}
	return out
}

func normalizeEditableFileTaskIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	seen := map[string]struct{}{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func sortEditableFileTasks(tasks []EditableFileTask) {
	sort.SliceStable(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			return tasks[i].ID < tasks[j].ID
		}
		return tasks[i].CreatedAt.After(tasks[j].CreatedAt)
	})
}

type EditableFileArtifactStore struct {
	root string
}

func NewEditableFileArtifactStore(dataDir string) *EditableFileArtifactStore {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		dataDir = "."
	}
	return &EditableFileArtifactStore{root: filepath.Join(dataDir, "files")}
}

func (s *EditableFileArtifactStore) Write(ctx context.Context, kind EditableFileTaskKind, taskID string, filename string, content []byte) (string, error) {
	if s == nil {
		return "", errors.New("editable file artifact store is nil")
	}
	if err := ctxErr(ctx); err != nil {
		return "", err
	}
	if !isAllowedEditableFileTaskKind(kind) {
		return "", fmt.Errorf("unsupported editable file kind: %s", kind)
	}
	taskID = strings.TrimSpace(taskID)
	filename = strings.TrimSpace(filename)
	if !isSafeSinglePathSegment(taskID) {
		return "", errors.New("invalid editable file task id")
	}
	if !isSafeSinglePathSegment(filename) {
		return "", errors.New("invalid editable file filename")
	}
	dir := filepath.Join(s.root, string(kind), taskID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create editable file artifact directory: %w", err)
	}
	if err := ensurePathUnderRoot(s.root, dir); err != nil {
		return "", err
	}
	fullPath := filepath.Join(dir, filename)
	if err := ensureParentUnderRoot(s.root, fullPath); err != nil {
		return "", err
	}
	if err := os.WriteFile(fullPath, content, 0o644); err != nil {
		return "", fmt.Errorf("write editable file artifact: %w", err)
	}
	return filepath.ToSlash(filepath.Join(string(kind), taskID, filename)), nil
}

func ResolveEditableFileDownloadPath(dataDir string, requestedPath string) (string, error) {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		dataDir = "."
	}
	requestedPath, ok := normalizeEditableFileArtifactRelativePath(requestedPath)
	if !ok {
		return "", errors.New("invalid file path")
	}
	if !isRegisteredEditableFileArtifactPath(dataDir, requestedPath) {
		return "", errors.New("editable file artifact is not registered")
	}
	root := filepath.Join(dataDir, "files")
	fullPath := filepath.Join(root, filepath.FromSlash(requestedPath))
	if err := ensurePathUnderRoot(root, fullPath); err != nil {
		return "", err
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return "", fmt.Errorf("stat editable file artifact: %w", err)
	}
	if info.IsDir() {
		return "", errors.New("directory download is not allowed")
	}
	return fullPath, nil
}

func isRegisteredEditableFileArtifactPath(dataDir string, requestedPath string) bool {
	tasks, err := NewEditableFileTaskStore(dataDir).List(context.Background())
	if err != nil {
		return false
	}
	for _, task := range tasks {
		if task.Result == nil {
			continue
		}
		if editableFileTaskResultURLMatchesPath(task.Result.PrimaryURL, requestedPath) || editableFileTaskResultURLMatchesPath(task.Result.ZipURL, requestedPath) {
			return true
		}
	}
	return false
}

func editableFileTaskResultURLMatchesPath(rawURL string, requestedPath string) bool {
	registered, ok := normalizeEditableFileArtifactRelativePath(rawURL)
	return ok && registered == requestedPath
}

func normalizeEditableFileArtifactRelativePath(rawPath string) (string, bool) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return "", false
	}
	if parsed, err := url.Parse(rawPath); err == nil && (parsed.Scheme != "" || parsed.Host != "") {
		rawPath = parsed.Path
	}
	rawPath = strings.TrimPrefix(rawPath, "/")
	rawPath = strings.TrimPrefix(rawPath, "files/")
	// Reject traversal before cleaning, including paths that would otherwise
	// normalize into another task's registered bearer-link artifact.
	if strings.ContainsAny(rawPath, "\\?#") || strings.IndexFunc(rawPath, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return "", false
	}
	if decoded, err := url.PathUnescape(rawPath); err != nil || decoded != rawPath {
		return "", false
	}
	for _, segment := range strings.Split(rawPath, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	cleaned := path.Clean("/" + rawPath)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	if strings.Contains(cleaned, "\x00") {
		return "", false
	}
	osPath := filepath.FromSlash(cleaned)
	if !filepath.IsLocal(osPath) || strings.HasPrefix(filepath.Clean(osPath), "..") {
		return "", false
	}
	return cleaned, true
}

func isAllowedEditableFileTaskKind(kind EditableFileTaskKind) bool {
	return kind == EditableFileTaskKindPPT || kind == EditableFileTaskKindPSD
}

func isSafeSinglePathSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	if filepath.IsAbs(segment) || strings.Contains(segment, "/") || strings.Contains(segment, "\\") {
		return false
	}
	return filepath.Clean(segment) == segment
}

func ensureParentUnderRoot(root string, path string) error {
	return ensurePathUnderRoot(root, filepath.Dir(path))
}

func ensurePathUnderRoot(root string, path string) error {
	rootEval, err := ensureEvalRoot(root)
	if err != nil {
		return err
	}
	pathEval, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("resolve editable file path: %w", err)
	}
	if !pathIsWithinRoot(rootEval, pathEval) {
		return errors.New("file path escapes editable file root")
	}
	return nil
}

func ensureEvalRoot(root string) (string, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("create editable file root: %w", err)
	}
	rootEval, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve editable file root: %w", err)
	}
	return rootEval, nil
}

func pathIsWithinRoot(root string, path string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, pathAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
