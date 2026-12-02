package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEditableFileTaskStoreUsesDataRootJSON(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	store := NewEditableFileTaskStore(dataDir)
	now := time.Date(2026, 6, 17, 12, 0, 0, 0, time.UTC)
	task := EditableFileTask{
		ID:        "task-1",
		OwnerID:   "owner-a",
		Kind:      EditableFileTaskKindPPT,
		Status:    EditableFileTaskStatusSuccess,
		Result:    &EditableFileTaskResult{PrimaryURL: "/files/ppt/task-1/result.pptx"},
		CreatedAt: now,
		UpdatedAt: now,
	}

	require.NoError(t, store.Upsert(context.Background(), task))

	storePath := filepath.Join(dataDir, "editable_file_tasks.json")
	_, err := os.Stat(storePath)
	require.NoError(t, err)

	loaded, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	require.Equal(t, task.ID, loaded[0].ID)
	require.Equal(t, task.OwnerID, loaded[0].OwnerID)
	require.Equal(t, task.Result.PrimaryURL, loaded[0].Result.PrimaryURL)
}

func TestEditableFileTaskStoreOwnerIsolationClientTaskIDAndMissing(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	ctx := context.Background()
	store := NewEditableFileTaskStore(t.TempDir())
	now := time.Date(2026, 6, 17, 12, 0, 0, 0, time.UTC)

	created, existed, err := store.CreateOrGetByClientTaskID(ctx, EditableFileTask{
		ID:           "task-owner-a",
		OwnerID:      "owner-a",
		ClientTaskID: "client-1",
		Kind:         EditableFileTaskKindPPT,
		Status:       EditableFileTaskStatusQueued,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	require.NoError(t, err)
	require.False(t, existed)
	require.Equal(t, "task-owner-a", created.ID)

	duplicate, existed, err := store.CreateOrGetByClientTaskID(ctx, EditableFileTask{
		ID:           "task-duplicate-should-not-exist",
		OwnerID:      "owner-a",
		ClientTaskID: "client-1",
		Kind:         EditableFileTaskKindPPT,
		Status:       EditableFileTaskStatusQueued,
		CreatedAt:    now.Add(time.Second),
		UpdatedAt:    now.Add(time.Second),
	})
	require.NoError(t, err)
	require.True(t, existed)
	require.Equal(t, "task-owner-a", duplicate.ID)

	sameClientDifferentKind, existed, err := store.CreateOrGetByClientTaskID(ctx, EditableFileTask{
		ID:           "task-owner-a-psd",
		OwnerID:      "owner-a",
		ClientTaskID: "client-1",
		Kind:         EditableFileTaskKindPSD,
		Status:       EditableFileTaskStatusQueued,
		CreatedAt:    now.Add(time.Second + time.Millisecond),
		UpdatedAt:    now.Add(time.Second + time.Millisecond),
	})
	require.NoError(t, err)
	require.False(t, existed)
	require.Equal(t, "task-owner-a-psd", sameClientDifferentKind.ID)

	otherOwner, existed, err := store.CreateOrGetByClientTaskID(ctx, EditableFileTask{
		ID:           "task-owner-b",
		OwnerID:      "owner-b",
		ClientTaskID: "client-1",
		Kind:         EditableFileTaskKindPPT,
		Status:       EditableFileTaskStatusQueued,
		CreatedAt:    now.Add(2 * time.Second),
		UpdatedAt:    now.Add(2 * time.Second),
	})
	require.NoError(t, err)
	require.False(t, existed)
	require.Equal(t, "task-owner-b", otherOwner.ID)

	ownerTasks, missing, err := store.ListByOwner(ctx, "owner-a", []string{"task-owner-a", "task-owner-b", "missing-task"})
	require.NoError(t, err)
	require.Len(t, ownerTasks, 1)
	require.Equal(t, "task-owner-a", ownerTasks[0].ID)
	require.ElementsMatch(t, []string{"task-owner-b", "missing-task"}, missing)

	allOwnerA, missing, err := store.ListByOwner(ctx, "owner-a", nil)
	require.NoError(t, err)
	require.Empty(t, missing)
	require.Len(t, allOwnerA, 2)
	require.ElementsMatch(t, []string{"task-owner-a", "task-owner-a-psd"}, []string{allOwnerA[0].ID, allOwnerA[1].ID})

	allTasks, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, allTasks, 3)
}

func TestEditableFileTaskStoreCreateRecoversUnfinishedTasksAsError(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	now := time.Date(2026, 6, 17, 12, 0, 0, 0, time.UTC)
	seed := []EditableFileTask{
		{ID: "queued-task", OwnerID: "owner-a", Kind: EditableFileTaskKindPPT, Status: EditableFileTaskStatusQueued, CreatedAt: now, UpdatedAt: now},
		{ID: "running-task", OwnerID: "owner-a", Kind: EditableFileTaskKindPSD, Status: EditableFileTaskStatusRunning, CreatedAt: now, UpdatedAt: now},
		{ID: "success-task", OwnerID: "owner-a", Kind: EditableFileTaskKindPPT, Status: EditableFileTaskStatusSuccess, CreatedAt: now, UpdatedAt: now},
	}
	encoded, err := json.Marshal(seed)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "editable_file_tasks.json"), encoded, 0o644))

	store := NewEditableFileTaskStore(dataDir)
	loaded, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, loaded, 3)

	byID := map[string]EditableFileTask{}
	for _, task := range loaded {
		byID[task.ID] = task
	}
	require.Equal(t, EditableFileTaskStatusError, byID["queued-task"].Status)
	require.Contains(t, byID["queued-task"].Error, "服务已重启")
	require.Equal(t, EditableFileTaskStatusError, byID["running-task"].Status)
	require.Contains(t, byID["running-task"].Error, "未完成的任务已中断")
	require.Equal(t, EditableFileTaskStatusSuccess, byID["success-task"].Status)
}

func TestEditableFileTaskStoreUpsertReplacesExistingTask(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	store := NewEditableFileTaskStore(t.TempDir())
	first := EditableFileTask{ID: "task-1", OwnerID: "owner-a", Kind: EditableFileTaskKindPPT, Status: EditableFileTaskStatusRunning}
	second := EditableFileTask{ID: "task-1", OwnerID: "owner-a", Kind: EditableFileTaskKindPPT, Status: EditableFileTaskStatusSuccess, Result: &EditableFileTaskResult{PrimaryURL: "/files/ppt/task-1/result.pptx"}}

	require.NoError(t, store.Upsert(context.Background(), first))
	require.NoError(t, store.Upsert(context.Background(), second))

	loaded, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	require.Equal(t, EditableFileTaskStatusSuccess, loaded[0].Status)
	require.Equal(t, second.Result.PrimaryURL, loaded[0].Result.PrimaryURL)
}

func TestEditableFileArtifactStoreWritesUnderAllowedKindRoot(t *testing.T) {
	dataDir := t.TempDir()
	artifacts := NewEditableFileArtifactStore(dataDir)

	relPath, err := artifacts.Write(context.Background(), EditableFileTaskKindPPT, "task-1", "result.pptx", []byte("pptx"))
	require.NoError(t, err)
	require.Equal(t, filepath.ToSlash(filepath.Join("ppt", "task-1", "result.pptx")), relPath)

	fullPath := filepath.Join(dataDir, "files", filepath.FromSlash(relPath))
	content, err := os.ReadFile(fullPath)
	require.NoError(t, err)
	require.Equal(t, []byte("pptx"), content)
}

func TestEditableFileArtifactStoreRejectsInvalidKindAndTraversal(t *testing.T) {
	artifacts := NewEditableFileArtifactStore(t.TempDir())

	_, err := artifacts.Write(context.Background(), EditableFileTaskKind("txt"), "task-1", "result.txt", []byte("bad"))
	require.Error(t, err)

	_, err = artifacts.Write(context.Background(), EditableFileTaskKindPPT, "../escape", "result.pptx", []byte("bad"))
	require.Error(t, err)

	_, err = artifacts.Write(context.Background(), EditableFileTaskKindPPT, "task-1", "../escape.pptx", []byte("bad"))
	require.Error(t, err)
}

func TestResolveEditableFileDownloadPathAllowsOnlyRegisteredTaskArtifacts(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	artifacts := NewEditableFileArtifactStore(dataDir)
	primaryRel, err := artifacts.Write(context.Background(), EditableFileTaskKindPPT, "task-1", "result.pptx", []byte("pptx"))
	require.NoError(t, err)
	zipRel, err := artifacts.Write(context.Background(), EditableFileTaskKindPPT, "task-1", "result.zip", []byte("zip"))
	require.NoError(t, err)
	unregisteredRel, err := artifacts.Write(context.Background(), EditableFileTaskKindPPT, "task-1", "debug.txt", []byte("debug"))
	require.NoError(t, err)

	store := NewEditableFileTaskStore(dataDir)
	require.NoError(t, store.Upsert(context.Background(), EditableFileTask{
		ID:      "task-1",
		OwnerID: "owner-a",
		Kind:    EditableFileTaskKindPPT,
		Status:  EditableFileTaskStatusSuccess,
		Result: &EditableFileTaskResult{
			ConversationID: "conv-1",
			PrimaryURL:     "/files/" + primaryRel,
			ZipURL:         "/files/" + zipRel,
		},
	}))

	primaryPath, err := ResolveEditableFileDownloadPath(dataDir, primaryRel)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dataDir, "files", filepath.FromSlash(primaryRel)), primaryPath)

	zipPath, err := ResolveEditableFileDownloadPath(dataDir, zipRel)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dataDir, "files", filepath.FromSlash(zipRel)), zipPath)

	_, err = ResolveEditableFileDownloadPath(dataDir, unregisteredRel)
	require.Error(t, err)

	_, err = ResolveEditableFileDownloadPath(dataDir, "../editable_file_tasks.json")
	require.Error(t, err)

	_, err = ResolveEditableFileDownloadPath(dataDir, "ppt/task-1")
	require.Error(t, err)
}

func TestResolveEditableFileDownloadPathRejectsRegisteredSymlinkEscape(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	outside := filepath.Join(dataDir, "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o644))

	allowedDir := filepath.Join(dataDir, "files", "ppt")
	require.NoError(t, os.MkdirAll(allowedDir, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(allowedDir, "escape.pptx")))

	store := NewEditableFileTaskStore(dataDir)
	require.NoError(t, store.Upsert(context.Background(), EditableFileTask{
		ID:      "task-escape",
		OwnerID: "owner-a",
		Kind:    EditableFileTaskKindPPT,
		Status:  EditableFileTaskStatusSuccess,
		Result:  &EditableFileTaskResult{PrimaryURL: "/files/ppt/escape.pptx"},
	}))

	_, err := ResolveEditableFileDownloadPath(dataDir, "ppt/escape.pptx")
	require.Error(t, err)
}
