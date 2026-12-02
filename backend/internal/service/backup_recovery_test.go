//go:build unit

package service

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type backupDelayedReadRepo struct {
	*mockSettingRepo
	fired  atomic.Bool
	loaded chan struct{}
	resume chan struct{}
}

func (r *backupDelayedReadRepo) GetValue(ctx context.Context, key string) (string, error) {
	value, err := r.mockSettingRepo.GetValue(ctx, key)
	if key == settingKeyBackupRecords && r.fired.CompareAndSwap(false, true) {
		close(r.loaded)
		<-r.resume
	}
	return value, err
}
func TestBackupRecovery_RestartPreservesPeerArchive(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	writer := newTestBackupService(repo, &mockDumper{}, store)
	started := time.Now().UTC()
	record := archiveRecord("now-permanent", started.Format(time.RFC3339))
	record.Status = "running"
	record.S3Key = "now-permanent.sql.gz"
	store.objects[record.S3Key] = []byte("important archive")
	require.NoError(t, writer.saveRecord(ctx, record))

	restarting := newTestBackupService(repo, &mockDumper{}, store)
	delayedRepo := &backupDelayedReadRepo{mockSettingRepo: repo, loaded: make(chan struct{}), resume: make(chan struct{})}
	restarting.settingRepo = delayedRepo
	cache := &fakeLeaderLockCache{}
	writer.SetLeaderLock(cache, nil)
	restarting.SetLeaderLock(cache, nil)
	done := make(chan struct{})
	go func() { restarting.recoverStaleRecords(); close(done) }()
	<-delayedRepo.loaded
	record.Status = "completed"
	// Recovery must own the writer lock across its read and decision. The peer
	// completes only after recovery releases it; the young operation is active.
	require.Equal(t, restarting.instanceID, cache.heldBy("backup:records:writer"))
	written := make(chan error, 1)
	go func() { written <- writer.saveRecordWithArchive(ctx, record, archiveSchedule(started.Day())) }()
	close(delayedRepo.resume)
	<-done
	require.NoError(t, <-written)
	require.NotNil(t, record.MonthlyArchive)
	restarting.recoverStaleRecords()
	saved, err := writer.GetBackupRecord(ctx, record.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.MonthlyArchive)
	require.Equal(t, "completed", saved.Status, "completed permanent archive was overwritten by stale restart snapshot")
	require.Contains(t, store.objects, record.S3Key, "restart must not delete completed permanent archive")
}

func TestBackupRecovery_RestoreRejectsRemovedArchive(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	cleaner := newTestBackupService(repo, &mockDumper{}, store)
	for i, id := range []string{"old", "new"} {
		record := archiveRecord(id, []string{"2026-09-01T04:00:00Z", "2026-09-15T04:00:00Z"}[i])
		record.MonthlyArchive = &BackupMonthlyArchive{RetainCount: 1}
		record.S3Key = id
		store.objects[id] = []byte("payload")
		require.NoError(t, cleaner.saveRecord(ctx, record))
	}
	restoring := newTestBackupService(repo, &mockDumper{}, store)
	delayedRepo := &backupDelayedReadRepo{mockSettingRepo: repo, loaded: make(chan struct{}), resume: make(chan struct{})}
	restoring.settingRepo = delayedRepo
	cache := &fakeLeaderLockCache{}
	cleaner.SetLeaderLock(cache, nil)
	restoring.SetLeaderLock(cache, nil)
	result := make(chan error)
	go func() { _, err := restoring.StartRestore(ctx, "old"); result <- err }()
	<-delayedRepo.loaded
	cfg := archiveSchedule(1, 15)
	cfg.MonthlyArchive.RetainCount = 1
	require.NoError(t, cleaner.cleanupOldBackups(ctx, cfg))
	require.NotContains(t, store.objects, "old")
	close(delayedRepo.resume)
	err := <-result
	restoring.wg.Wait()
	saved, getErr := cleaner.GetBackupRecord(ctx, "old")
	require.Nil(t, saved)
	require.ErrorIs(t, err, ErrBackupNotFound, "restore must not start against a deleted archive")
	require.ErrorIs(t, getErr, ErrBackupNotFound, "cleanup-deleted archive must not be resurrected")
}

type backupBlockingRestoreDumper struct {
	mockDumper
	entered chan struct{}
	resume  chan struct{}
}

func (d *backupBlockingRestoreDumper) Restore(ctx context.Context, data io.Reader) error {
	close(d.entered)
	select {
	case <-d.resume:
	case <-ctx.Done():
		return ctx.Err()
	}
	return d.mockDumper.Restore(ctx, data)
}

func TestBackupRecovery_SynchronousRestoreProtectsFromPeerDeletion(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	dumper := &backupBlockingRestoreDumper{entered: make(chan struct{}), resume: make(chan struct{})}
	svc := newTestBackupService(repo, dumper, store)
	peer := newTestBackupService(repo, &mockDumper{}, store)
	cache := &fakeLeaderLockCache{}
	svc.SetLeaderLock(cache, nil)
	peer.SetLeaderLock(cache, nil)
	record := archiveRecord("sync-restore", time.Now().AddDate(-1, 0, 0).Format(time.RFC3339))
	record.S3Key = record.ID
	store.objects[record.ID] = gzipBackupBytes(t, []byte("restore payload"))
	require.NoError(t, svc.saveRecord(ctx, record))
	done := make(chan error, 1)
	go func() { done <- svc.RestoreBackup(ctx, record.ID) }()
	select {
	case <-dumper.entered:
	case <-time.After(5 * time.Second):
		close(dumper.resume)
		t.Fatal("restore did not enter dumper")
	}
	deleteErr := peer.DeleteBackup(ctx, record.ID)
	cleanupErr := peer.cleanupOldBackups(ctx, archiveSchedule(1))
	_, reserveErr := peer.beginBackupRestore(ctx, record.ID)
	close(dumper.resume)
	require.NoError(t, <-done)
	require.ErrorIs(t, deleteErr, ErrRestoreInProgress)
	require.NoError(t, cleanupErr)
	require.ErrorIs(t, reserveErr, ErrRestoreInProgress)
	saved, err := peer.GetBackupRecord(ctx, record.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", saved.RestoreStatus)
	require.NotEmpty(t, saved.RestoredAt)
	require.Equal(t, []byte("restore payload"), dumper.restored)
	require.Contains(t, store.objects, record.ID)
	require.Empty(t, store.deletedKeys)
}

func TestBackupRecovery_SynchronousRestoreRequiresDurableProtection(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	dumper := &mockDumper{}
	svc := newTestBackupService(repo, dumper, store)
	record := archiveRecord("sync-failed-reservation", time.Now().Format(time.RFC3339))
	record.S3Key = record.ID
	store.objects[record.ID] = gzipBackupBytes(t, []byte("must not restore"))
	require.NoError(t, svc.saveRecord(ctx, record))
	svc.settingRepo = &backupFailRecordWriteRepo{repo}
	require.ErrorIs(t, svc.RestoreBackup(ctx, record.ID), context.DeadlineExceeded)
	require.Empty(t, dumper.restored)
	saved, err := svc.GetBackupRecord(ctx, record.ID)
	require.NoError(t, err)
	require.Empty(t, saved.RestoreStatus)
	require.Contains(t, store.objects, record.ID)
}

type backupFailNthRecordWriteRepo struct {
	*mockSettingRepo
	writes int
	failAt int
}

func (r *backupFailNthRecordWriteRepo) Set(ctx context.Context, key, value string) error {
	if key == settingKeyBackupRecords {
		r.writes++
		if r.writes == r.failAt {
			return context.DeadlineExceeded
		}
	}
	return r.mockSettingRepo.Set(ctx, key, value)
}

func TestBackupRecovery_DeletionWritesFailClosedAndRemainRetryable(t *testing.T) {
	for _, mode := range []struct {
		name    string
		archive bool
		cleanup bool
	}{
		{"manual", false, false},
		{"manual-archive", true, false},
		{"cleanup", false, true},
		{"cleanup-archive", true, true},
	} {
		for _, failure := range []struct {
			name string
			at   int
		}{{"intent", 1}, {"final", 2}} {
			t.Run(mode.name+"/"+failure.name, func(t *testing.T) {
				ctx := context.Background()
				repo := newMockSettingRepo()
				seedS3Config(t, repo)
				store := newMockObjectStore()
				svc := newTestBackupService(repo, &mockDumper{}, store)
				record := archiveRecord("old", time.Now().AddDate(-1, 0, 0).Format(time.RFC3339))
				record.S3Key = "old-object"
				record.Parts = []BackupPart{{Index: 1, S3Key: "old-part", SizeBytes: 3}}
				if mode.archive {
					record.MonthlyArchive = &BackupMonthlyArchive{RetainCount: 1}
				}
				for _, key := range backupObjectKeys(record) {
					store.objects[key] = []byte("old")
				}
				require.NoError(t, svc.saveRecord(ctx, record))
				newest := archiveRecord("new", time.Now().Format(time.RFC3339))
				if mode.archive {
					newest.MonthlyArchive = &BackupMonthlyArchive{RetainCount: 1}
				}
				require.NoError(t, svc.saveRecord(ctx, newest))
				permanent := archiveRecord("permanent", record.StartedAt)
				permanent.MonthlyArchive = &BackupMonthlyArchive{}
				permanent.S3Key = "permanent-object"
				store.objects[permanent.S3Key] = []byte("permanent")
				require.NoError(t, svc.saveRecord(ctx, permanent))
				before := repo.data[settingKeyBackupRecords]
				failing := &backupFailNthRecordWriteRepo{mockSettingRepo: repo, failAt: failure.at}
				svc.settingRepo = failing
				operation := func(service *BackupService) error {
					if mode.cleanup {
						return service.cleanupOldBackups(ctx, &BackupScheduleConfig{RetainCount: 1})
					}
					if mode.archive {
						return service.DeleteArchivedBackup(ctx, record.ID)
					}
					return service.DeleteBackup(ctx, record.ID)
				}
				require.ErrorIs(t, operation(svc), context.DeadlineExceeded)
				saved, err := svc.GetBackupRecord(ctx, record.ID)
				require.NoError(t, err)
				require.Equal(t, record.S3Key, saved.S3Key)
				require.Equal(t, record.Parts, saved.Parts)
				require.Equal(t, record.MonthlyArchive, saved.MonthlyArchive)
				if failure.at == 1 {
					require.Equal(t, before, repo.data[settingKeyBackupRecords])
					require.Empty(t, store.deletedKeys)
					for _, key := range backupObjectKeys(record) {
						require.Contains(t, store.objects, key)
					}
				} else {
					require.Equal(t, "failed", saved.Status)
					require.Equal(t, backupDeletionPendingProgress, saved.Progress)
					for _, key := range backupObjectKeys(record) {
						require.NotContains(t, store.objects, key)
					}
					_, err = svc.beginBackupRestore(ctx, record.ID)
					require.Error(t, err)
					_, err = svc.GetBackupDownloadURL(ctx, record.ID)
					require.Error(t, err)
					require.Error(t, svc.saveRecordWithArchive(ctx, record, archiveSchedule(1)))
					staleRestore := *record
					staleRestore.RestoreStatus = "completed"
					require.Error(t, svc.saveRestoreRecord(ctx, &staleRestore))
				}
				// Retry from a fresh instance; a committed intent survives policy changes.
				restarted := newTestBackupService(repo, &mockDumper{}, store)
				if failure.at == 2 && mode.cleanup {
					require.NoError(t, restarted.cleanupOldBackups(ctx, &BackupScheduleConfig{}))
				} else {
					require.NoError(t, operation(restarted))
				}
				_, err = restarted.GetBackupRecord(ctx, record.ID)
				require.ErrorIs(t, err, ErrBackupNotFound)
				_, err = restarted.GetBackupRecord(ctx, permanent.ID)
				require.NoError(t, err)
				require.Contains(t, store.objects, permanent.S3Key)
			})
		}
	}
}

type backupFailRecordWriteRepo struct{ *mockSettingRepo }

func (r *backupFailRecordWriteRepo) Set(ctx context.Context, key, value string) error {
	if key == settingKeyBackupRecords {
		return context.DeadlineExceeded
	}
	return r.mockSettingRepo.Set(ctx, key, value)
}
func TestBackupRecovery_RestoreRequiresDurableProtection(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	svc := newTestBackupService(repo, &mockDumper{}, store)
	record := archiveRecord("finite-archive", "2026-09-01T04:00:00Z")
	record.MonthlyArchive = &BackupMonthlyArchive{RetainCount: 1}
	record.S3Key = record.ID
	require.NoError(t, svc.saveRecord(ctx, record))
	svc.settingRepo = &backupFailRecordWriteRepo{repo}
	_, err := svc.StartRestore(ctx, record.ID)
	svc.wg.Wait()
	require.Error(t, err, "failed restore-running marker must prevent restore from starting")
}

func TestBackupRecovery_ActiveAndLegacyRestoresKeepProtection(t *testing.T) {
	ctx := context.Background()
	svc := newTestBackupService(newMockSettingRepo(), &mockDumper{}, newMockObjectStore())
	for _, id := range []string{"active", "legacy"} {
		record := archiveRecord(id, time.Now().AddDate(-1, 0, 0).Format(time.RFC3339))
		record.MonthlyArchive = &BackupMonthlyArchive{RetainCount: 0}
		record.RestoreStatus = "running"
		if id == "active" {
			record.RestoreStartedAt = time.Now().Format(time.RFC3339)
		}
		require.NoError(t, svc.saveRecord(ctx, record))
	}
	svc.recoverStaleRecords()
	for _, id := range []string{"active", "legacy"} {
		record, err := svc.GetBackupRecord(ctx, id)
		require.NoError(t, err)
		require.Equal(t, "running", record.RestoreStatus)
		require.NotEmpty(t, record.RestoreStartedAt)
		require.ErrorIs(t, svc.DeleteArchivedBackup(ctx, id), ErrRestoreInProgress)
	}
}

func TestBackupRecovery_FailedStateWriteNeverDeletesObjects(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	svc := newTestBackupService(repo, &mockDumper{}, store)
	record := archiveRecord("interrupted", time.Now().Add(-time.Hour).Format(time.RFC3339))
	record.Status, record.S3Key = "running", "interrupted.sql.gz"
	store.objects[record.S3Key] = []byte("payload")
	require.NoError(t, svc.saveRecord(ctx, record))
	svc.settingRepo = &backupFailRecordWriteRepo{repo}
	svc.recoverStaleRecords()
	saved, err := svc.GetBackupRecord(ctx, record.ID)
	require.NoError(t, err)
	require.Equal(t, "running", saved.Status)
	require.Contains(t, store.objects, record.S3Key)
	require.Empty(t, store.deletedKeys)
}

func TestBackupRecovery_RestoreReservationProtectsFromPeerCleanup(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	svc := newTestBackupService(repo, &mockDumper{}, store)
	peer := newTestBackupService(repo, &mockDumper{}, store)
	cache := &fakeLeaderLockCache{}
	svc.SetLeaderLock(cache, nil)
	peer.SetLeaderLock(cache, nil)
	record := archiveRecord("old", time.Now().AddDate(-1, 0, 0).Format(time.RFC3339))
	record.S3Key = record.ID
	store.objects[record.ID] = []byte("payload")
	require.NoError(t, svc.saveRecord(ctx, record))
	restoring, err := svc.beginBackupRestore(ctx, record.ID)
	require.NoError(t, err)
	require.Equal(t, "running", restoring.RestoreStatus)
	_, err = peer.beginBackupRestore(ctx, record.ID)
	require.ErrorIs(t, err, ErrRestoreInProgress)
	require.NoError(t, peer.cleanupOldBackups(ctx, archiveSchedule(1)))
	require.Contains(t, store.objects, record.ID)
	require.ErrorIs(t, peer.DeleteBackup(ctx, record.ID), ErrRestoreInProgress)
}

func TestBackupRecovery_FailedRestoreCannotRecreateMissingRecord(t *testing.T) {
	ctx := context.Background()
	svc := newTestBackupService(newMockSettingRepo(), &mockDumper{}, newMockObjectStore())
	record := archiveRecord("removed", time.Now().Format(time.RFC3339))
	record.RestoreStatus = "failed"
	require.ErrorIs(t, svc.saveRestoreRecord(ctx, record), ErrBackupNotFound)
	_, err := svc.GetBackupRecord(ctx, record.ID)
	require.ErrorIs(t, err, ErrBackupNotFound)
}

func TestBackupRecovery_LateRestoreResultCannotReleaseNewProtection(t *testing.T) {
	ctx := context.Background()
	svc := newTestBackupService(newMockSettingRepo(), &mockDumper{}, newMockObjectStore())
	record := archiveRecord("restoring", time.Now().AddDate(-1, 0, 0).Format(time.RFC3339))
	record.RestoreStatus = "running"
	record.RestoreStartedAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
	require.NoError(t, svc.saveRecord(ctx, record))
	svc.recoverStaleRecords()
	current, err := svc.beginBackupRestore(ctx, record.ID)
	require.NoError(t, err)
	for _, status := range []string{"failed", "completed"} {
		record.RestoreStatus = status
		require.Error(t, svc.saveRestoreRecord(ctx, record))
		saved, err := svc.GetBackupRecord(ctx, record.ID)
		require.NoError(t, err)
		require.Equal(t, "running", saved.RestoreStatus)
		require.Equal(t, current.RestoreStartedAt, saved.RestoreStartedAt)
		require.ErrorIs(t, svc.DeleteBackup(ctx, record.ID), ErrRestoreInProgress)
	}
}
