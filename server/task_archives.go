package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/archivestore"
	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
	"github.com/telagod/safeguard/traffic"
)

const taskArchivePollInterval = 2 * time.Second

type archiveBatchRequest struct {
	TaskIDs    []string `json:"task_ids"`
	ArchiveIDs []int64  `json:"archive_ids"`
}

type archiveBatchItem struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Queued  bool   `json:"queued"`
	Error   string `json:"error,omitempty"`
	Archive int64  `json:"archive_id,omitempty"`
}

// initTaskArchiveStore captures credentials before New scrubs the process environment.
func (s *Server) initTaskArchiveStore() {
	if s.m == nil || s.m.pg == nil {
		return
	}
	s.archiveStore, s.archiveStoreErr = archivestore.FromEnv()
	if s.archiveStoreErr != nil {
		log.Printf("[task-archive] storage configuration: %v", s.archiveStoreErr)
	} else if s.archiveStore != nil {
		log.Printf("[task-archive] new archives use S3 object storage with full SHA-256 readback verification")
	}
	logCustomArchiveFilter()
}

func (s *Server) startTaskArchiveWorker() {
	if s.m == nil || s.m.pg == nil || s.ctx.Err() != nil || !s.ownsDispatch() {
		return
	}
	if err := s.m.pg.RecoverTaskArchiveJobs(); err != nil {
		log.Printf("[task-archive] worker disabled because database recovery failed: %v", err)
		return
	}
	recoveryFailed := false
	if err := recoverTaskArchiveStages(s.m.dir, s.m.pg, s.execPriv); err != nil {
		log.Printf("[task-archive] recover file staging: %v", err)
		recoveryFailed = true
	}
	if err := recoverTaskArchiveRestoreStages(s.m.dir, s.m.pg); err != nil {
		log.Printf("[task-archive] recover restore staging: %v", err)
		recoveryFailed = true
	}
	if err := recoverTaskArchiveDeletePackages(s.m.dir, s.m.pg); err != nil {
		log.Printf("[task-archive] recover delete packages: %v", err)
		recoveryFailed = true
	}
	if recoveryFailed || s.ctx.Err() != nil || !s.ownsDispatch() {
		log.Printf("[task-archive] worker disabled because startup recovery is incomplete")
		return
	}
	s.archiveWG.Go(func() {
		ticker := time.NewTicker(taskArchivePollInterval)
		defer ticker.Stop()
		for {
			if err := s.runOneTaskArchiveJob(); err != nil {
				log.Printf("[task-archive] worker: %v", err)
			}
			select {
			case <-s.ctx.Done():
				return
			case <-s.archiveWake:
			case <-ticker.C:
			}
		}
	})
	s.notifyTaskArchiveWorker()
}

func (s *Server) notifyTaskArchiveWorker() {
	if s == nil || s.archiveWake == nil {
		return
	}
	select {
	case s.archiveWake <- struct{}{}:
	default:
	}
}

func (s *Server) runOneTaskArchiveJob() error {
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	// Retry deferred remote cleanup before claiming more work. Failed cleanup
	// keeps its durable journal and does not block unrelated local archives.
	if err := s.recoverRemoteArchiveJournals(); err != nil {
		log.Printf("[task-archive] deferred object cleanup: %v", err)
	}
	job, err := s.m.pg.ClaimTaskArchiveJob(s.ctx)
	if err != nil || job == nil {
		return err
	}
	if runErr := s.runClaimedTaskArchiveJob(job); runErr != nil {
		if failErr := s.m.pg.FailTaskArchiveJob(job.ID, job.State, runErr); failErr != nil {
			return errors.Join(runErr, failErr)
		}
		return fmt.Errorf("archive job %d (%s): %w", job.ID, job.State, runErr)
	}
	// Drain another queued item without waiting for the periodic poll.
	s.notifyTaskArchiveWorker()
	return nil
}

// runClaimedTaskArchiveJob runs one claimed job and turns a panic below it into
// an ordinary job failure. The worker goroutine has no other recover: a panic
// there (the S3 upload manager dereferences a nil UploadId when an endpoint
// answers CreateMultipartUpload without one) would end the whole server with the
// job half done. The job's deferred rollbacks have already run when the panic is
// recovered here, so the caller fails the job with its source data in place.
func (s *Server) runClaimedTaskArchiveJob(job *pgdb.TaskArchive) (runErr error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[task-archive] archive job %d (%s) panicked: %v\n%s", job.ID, job.State, r, debug.Stack())
			runErr = fmt.Errorf("archive worker panic: %v", r)
		}
	}()
	switch job.State {
	case pgdb.Archiving:
		return s.archiveTask(job)
	case pgdb.Restoring:
		return s.restoreTaskArchive(job)
	case pgdb.Deleting:
		return s.deleteTaskArchive(job)
	default:
		return fmt.Errorf("unknown claimed archive state %q", job.State)
	}
}

func (s *Server) archiveTask(job *pgdb.TaskArchive) (runErr error) {
	if s.archiveStoreErr != nil {
		return s.archiveStoreErr
	}
	taskID := strconv.FormatInt(job.TaskID, 10)
	if !s.beginTaskDelete(taskID) {
		return errors.New("task is already undergoing another archive or delete operation")
	}
	committed := false
	defer func() {
		if !committed {
			s.abortTaskDelete(taskID)
		}
	}()
	release, err := s.fenceTaskTeardown(s.ctx, taskID)
	if err != nil {
		return fmt.Errorf("fence task %s for archive: %w", taskID, err)
	}
	if release == nil {
		return pgdb.ErrTaskArchiveNotFound
	}
	keepFenced := false
	defer func() {
		if !committed {
			if keepFenced || errors.Is(runErr, pgdb.ErrTaskArchiveCommitUnknown) {
				// The original workspace can still be in staging. Preserve
				// the durable hold until recovery and an explicit retry.
				s.engine.stopUnconfirmed.Store(taskID, true)
			} else {
				release()
			}
		}
	}()
	s.cancelTaskChat(taskID, agent.AbortTaskDeleted)
	drainCtx, cancel := context.WithTimeout(s.ctx, taskDeleteDrainTimeout)
	defer cancel()
	if err := s.waitTaskQuiescent(drainCtx, taskID); err != nil {
		return errors.New("task still has running agents; pause it before retrying the archive")
	}
	if err := s.drainTaskSideQuestions(drainCtx, taskID); err != nil {
		return err
	}
	task, err := s.m.pg.GetTask(job.TaskID)
	if err != nil {
		return err
	}
	if task == nil {
		return pgdb.ErrTaskArchiveNotFound
	}
	if err := s.releaseTaskArchiveSandbox(taskID); err != nil {
		return err
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "stage_files", 10)
	fileStage, err := stageTaskArchiveFiles(s.m.dir, job.ID, taskID, task.ExplorationID)
	if err != nil {
		journal := filepath.Join(taskArchiveRoot(s.m.dir), ".staging", strconv.FormatInt(job.ID, 10), "journal.json")
		_, statErr := os.Lstat(journal)
		keepFenced = !os.IsNotExist(statErr)
		return err
	}
	defer func() {
		if !committed && !errors.Is(runErr, pgdb.ErrTaskArchiveCommitUnknown) {
			rollbackErr := fileStage.rollbackPublication(runErr)
			keepFenced = rollbackErr != nil
			runErr = errors.Join(runErr, rollbackErr)
		}
	}()
	records := &archiveRecords{dir: fileStage.root}
	defer records.Close()
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "snapshot_database", 20)
	snapshot, err := s.m.pg.SnapshotTaskArchiveWithLLMRecords(job.TaskID, records)
	if err != nil {
		return err
	}
	if err := records.seal(); err != nil {
		return err
	}
	if snapshot.ExplorationID != task.ExplorationID {
		return errors.New("the task's exploration record changed during the archive snapshot")
	}
	var receipt *traffic.TaskArchiveReceipt
	if s.m.traffic != nil {
		_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "snapshot_traffic", 38)
		receipt, err = s.m.traffic.ExportTaskArchive(job.TaskID, filepath.Join(fileStage.payload, "traffic"))
		if err != nil {
			return err
		}
	}
	snapshot.DataCounts["traffic"] = receipt.Count()
	archivePath := taskArchivePath(s.m.dir, job.ID, taskID)
	evidenceSnapshots, err := pgdb.ArchiveEvidenceSnapshots(snapshot)
	if err != nil {
		return err
	}
	if err = s.evidenceStore().CopySnapshots(s.ctx, evidenceSnapshots, filepath.Join(fileStage.payload, "evidence")); err != nil {
		return err
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "compress", 50)
	originalSize, compressedSize, checksum, _, err := packTaskArchive(archivePath, fileStage.payload, snapshot, loadCustomArchiveFilter(), records)
	if err != nil {
		return err
	}
	defer func() {
		if !committed && !errors.Is(runErr, pgdb.ErrTaskArchiveCommitUnknown) {
			runErr = errors.Join(runErr, discardArchivePackage(archivePath))
		}
	}()
	if err := records.Close(); err != nil {
		return err
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "verify_package", 60)
	if err := verifyTaskArchivePackage(archivePath, checksum, snapshot, snapshot.ArchiveRecordDigest(), receipt.FileChecksums(), evidenceSnapshots); err != nil {
		return fmt.Errorf("verify task archive before compaction: %w", err)
	}
	storedPath := archivePath
	var remoteJournal string
	if s.archiveStore != nil {
		storedPath = s.archiveStore.URI(job.TaskID, job.ID, checksum)
		remoteJournal, err = s.writeRemoteArchiveJournal(remoteArchiveJournal{
			ArchiveID: job.ID, URI: storedPath, LocalPath: archivePath, Operation: "upload",
		})
		if err != nil {
			return err
		}
		_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "upload_and_verify", 65)
		if err := s.archiveStore.Upload(s.ctx, storedPath, archivePath, checksum); err != nil {
			return err
		}
	}
	var trafficStage *traffic.HostDeleteStage
	if receipt.Count() > 0 {
		_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "compact_traffic", 68)
		trafficStage, err = s.m.traffic.StageDeleteTaskArchive(job.TaskID, receipt)
		if err != nil {
			return err
		}
		defer func() {
			if !committed {
				runErr = errors.Join(runErr, trafficStage.Rollback())
			}
		}()
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "compact_database", 78)
	if err := s.m.pg.CompleteTaskArchive(job.ID, snapshot, storedPath, checksum, originalSize, compressedSize); err != nil {
		return err
	}
	committed = true
	if remoteJournal != "" {
		// The journal also covers a crash after database commit but before local
		// package removal. Keep it if cleanup fails, so the worker can retry.
		if err := discardArchivePackage(archivePath); err == nil {
			_ = os.Remove(remoteJournal)
		}
	}
	if trafficStage != nil {
		if err := trafficStage.Commit(); err != nil {
			warning := "archive completed, but cleaning the archived traffic rows failed (the archive package can still restore it): " + err.Error()
			log.Printf("[task-archive] task %s: %s", taskID, warning)
			_ = s.m.pg.AppendTaskArchiveWarning(job.ID, warning)
		} else if retained := receipt.Count() - trafficStage.Deleted(); retained > 0 {
			_ = s.m.pg.AppendTaskArchiveWarning(job.ID, fmt.Sprintf("%d traffic records changed during packaging and were excluded from cleanup", retained))
		}
	}
	if err := fileStage.commit(); err != nil {
		warning := "archive completed, but cleaning the staging directory failed: " + err.Error()
		log.Printf("[task-archive] task %s: %s", taskID, warning)
		_ = s.m.pg.AppendTaskArchiveWarning(job.ID, warning)
	}
	s.engine.StopTask(taskID)
	s.taskAgentMu.Lock()
	delete(s.taskAgents, taskID)
	s.taskAgentMu.Unlock()
	s.m.forgetTask(taskID, job.TaskID)
	return nil
}

func (s *Server) restoreTaskArchive(job *pgdb.TaskArchive) (runErr error) {
	if err := s.validateStoredArchive(job.ArchivePath); err != nil {
		return err
	}
	if job.SHA256 == "" {
		return errors.New("cannot restore a task archive without its package checksum")
	}
	// A prior attempt may have committed PostgreSQL and files, then failed only
	// while consuming the package. Finish that cleanup without replaying rows.
	if restored, err := s.m.pg.IsTaskArchiveRestored(job.ID); err != nil {
		return err
	} else if restored {
		files, err := s.pendingRestoreReceipt(job)
		if err != nil {
			return err
		}
		return s.consumeRestoredArchive(job, files)
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "verify_package", 10)
	extracted, err := newRestoreExtraction(s.m.dir, fmt.Sprintf("%d-", job.ID))
	if err != nil {
		return err
	}
	defer func() {
		// Preserve the journal when rollback or commit acknowledgement
		// failed. Startup recovery will consult the database before cleanup.
		runErr = errors.Join(runErr, removeArchiveTree(s.m.dir, extracted, true))
	}()
	packagePath := job.ArchivePath
	if strings.HasPrefix(packagePath, "s3://") {
		_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "download_and_verify", 12)
		packagePath = filepath.Join(extracted, "download.tar.zst")
		if err := s.archiveStore.Download(s.ctx, job.ArchivePath, packagePath, job.SHA256, job.CompressedSize); err != nil {
			return err
		}
	}
	var snapshot pgdb.TaskArchiveSnapshot
	if err := readRestorePayload(s.m.dir, packagePath, job.SHA256, extracted, false, &snapshot); err != nil {
		return err
	}
	if snapshot.TaskID != job.TaskID || !pgdb.IsTaskArchiveFormatSupported(snapshot.FormatVersion) ||
		(job.FormatVersion > 0 && snapshot.FormatVersion != job.FormatVersion) {
		return pgdb.ErrTaskArchiveFormatMismatch
	}
	if err := pgdb.ValidateArchiveFindingHistory(&snapshot); err != nil {
		return err
	}
	// Archives made by older versions may still have a worker mounted on the
	// removed directory. Release it before installing the replacement workspace.
	if err := s.releaseTaskArchiveSandbox(strconv.FormatInt(job.TaskID, 10)); err != nil {
		return err
	}
	return s.restoreTaskArchivePayload(job, &snapshot, extracted)
}

// Kill stops commands but keeps the worker's bind/subPath mount and proxy alive.
// Directory staging needs Delete to finish first; an uncertain cleanup must
// leave the task files and archive package untouched so the job can be retried.
func (s *Server) releaseTaskArchiveSandbox(taskID string) error {
	return s.releaseTaskSandbox(s.ctx, taskID)
}

func (s *Server) releaseTaskSandbox(parent context.Context, taskID string) error {
	// Kubernetes cleanup waits for both worker and proxy Pod deletion. No
	// database transaction or admission mutex is held during runner calls.
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if s.engine != nil {
		tid, _ := strconv.ParseUint(taskID, 10, 64)
		lock := &s.engine.stopLocks[tid%uint64(len(s.engine.stopLocks))]
		lock.Lock()
		defer lock.Unlock()
		removed, err := s.engine.confirmPolicyRevocations(ctx, taskID)
		if err != nil {
			s.engine.stopUnconfirmed.Store(taskID, true)
			return fmt.Errorf("release task %s sandbox consumers: %w", taskID, err)
		}
		if removed {
			return nil
		}
	}
	if s.sandboxMode != sandbox.ModeRequired {
		return nil
	}
	if s.sandboxClient == nil {
		return fmt.Errorf("release task %s sandbox: %w", taskID, sandbox.ErrRunnerUnavailable)
	}
	// Older tasks may predate lease registration. Verify inventory even if
	// the only versioned receipts belonged to derived consumers.
	reply, err := s.sandboxClient.Delete(ctx, taskID)
	if err != nil {
		return fmt.Errorf("release task %s sandbox: %w", taskID, err)
	}
	if !reply.Deleted {
		return fmt.Errorf("release task %s sandbox: deletion unconfirmed", taskID)
	}
	return nil
}

func (s *Server) restoreTaskArchivePayload(job *pgdb.TaskArchive, snapshot *pgdb.TaskArchiveSnapshot, extracted string) (runErr error) {
	if err := pgdb.ValidateTaskArchiveControl(snapshot); err != nil {
		return err
	}
	// Bind transcripts to the verified manifest before importing any streams.
	plan, err := planArchiveRestoreFiles(s.m.dir, extracted, strconv.FormatInt(job.TaskID, 10), snapshot.ExplorationID)
	if err != nil {
		return err
	}
	var llmRecordsFile *os.File
	relative, hasStreamedLLMRecords := snapshot.StreamedTables["llm_records"]
	if len(snapshot.StreamedTables) > 0 &&
		(snapshot.FormatVersion < 2 || !hasStreamedLLMRecords || len(snapshot.StreamedTables) != 1 ||
			relative != pgdb.TaskArchiveLLMRecordsPath) {
		return pgdb.ErrTaskArchiveFormatMismatch
	}
	if hasStreamedLLMRecords {
		data, err := openArchiveRestoreRoot(s.m.dir)
		if err != nil {
			return err
		}
		defer data.Close()
		llmRecordsFile, err = data.openRegular(filepath.Join(extracted, filepath.FromSlash(relative)))
		if err != nil {
			return err
		}
		defer func() {
			if llmRecordsFile != nil {
				_ = llmRecordsFile.Close()
			}
		}()
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "restore_traffic", 35)
	trafficDir := filepath.Join(extracted, "traffic")
	count, hasCount := snapshot.DataCounts["traffic"]
	if snapshot.FormatVersion >= pgdb.TaskArchiveHistoryVersion {
		if !hasCount {
			return fmt.Errorf("%w: missing task traffic count", pgdb.ErrTaskArchiveFormatMismatch)
		}
		if _, err := s.m.traffic.ImportTaskArchive(trafficDir, job.TaskID, count); err != nil {
			return err
		}
	} else if _, err := s.m.traffic.ImportLegacyTaskArchive(trafficDir, count); err != nil {
		return err
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "restore_files", 55)
	files, err := plan.install(job.ID, s.execPriv, job.SHA256)
	if err != nil {
		return err
	}
	databaseRestored := false
	defer func() {
		if !databaseRestored && !errors.Is(runErr, pgdb.ErrTaskArchiveCommitUnknown) {
			if err := files.rollback(); err != nil {
				runErr = errors.Join(runErr, err)
			} else {
				runErr = errors.Join(runErr, removeArchiveTree(s.m.dir, extracted, false))
			}
		}
	}()
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "restore_database", 70)
	evidenceDir := filepath.Join(extracted, "evidence")
	var warnings []string
	if llmRecordsFile != nil {
		warnings, err = s.evidenceStore().RestoreTaskArchive(s.ctx, job, snapshot, evidenceDir, llmRecordsFile)
		// A late close error on the read-only stream cannot undo a
		// committed database transaction. Keep the installed files.
		databaseRestored = err == nil
		closeErr := llmRecordsFile.Close()
		llmRecordsFile = nil
		err = errors.Join(err, closeErr)
	} else {
		warnings, err = s.evidenceStore().RestoreTaskArchive(s.ctx, job, snapshot, evidenceDir, nil)
		databaseRestored = err == nil
	}
	if err != nil {
		return err
	}
	for _, warning := range warnings {
		log.Printf("[task-archive] restored task %d with warning: %s", job.TaskID, warning)
	}
	if len(warnings) > 0 {
		if _, err := s.m.pg.Exploration(snapshot.ExplorationID).AppendActivity(pgdb.Activity{
			Worker: "system", Kind: "system", Summary: "task restore completed, but some associations were degraded", Detail: strings.Join(warnings, "\n"),
		}); err != nil {
			log.Printf("[task-archive] persist restore warnings for task %d: %v", job.TaskID, err)
		}
	}
	return s.consumeRestoredArchive(job, files)
}

func (s *Server) consumeRestoredArchive(job *pgdb.TaskArchive, files *taskArchiveRestoreFiles) error {
	if err := files.confirmInstall(); err != nil {
		return err
	}
	if !files.databaseRestored {
		files.databaseRestored = true
		if err := files.writeJournal(s.m.dir, job.ID, job.TaskID); err != nil {
			files.databaseRestored = false
			return err
		}
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "consume_package", 95)
	if err := s.removeStoredArchive(job.ArchivePath); err != nil {
		return err
	}
	if !strings.HasPrefix(job.ArchivePath, "s3://") {
		if err := syncDir(filepath.Dir(job.ArchivePath)); err != nil {
			return err
		}
	}
	if err := s.m.pg.CompleteTaskArchiveRestore(job.ID); err != nil {
		return err
	}
	if err := files.release(); err != nil {
		log.Printf("[task-archive] clean completed restore %d on restart: %v", job.ID, err)
	}
	s.loadRestoredTask(job.TaskID)
	return nil
}

func (s *Server) loadRestoredTask(taskID int64) {
	id := strconv.FormatInt(taskID, 10)
	var restored *Task
	for _, task := range s.m.LoadExisting() {
		if task.ID == id {
			restored = task
			break
		}
	}
	if restored == nil {
		if task, ok := s.m.Task(id); ok {
			restored = task
		}
	}
	if restored == nil {
		return
	}
	lifecycle := restored.lifecycleSnapshot()
	if lifecycle.Paused {
		s.engine.Pause(id, agent.AbortPausedOnReload)
	}
	if !isTerminalStatus(lifecycle.Status) {
		s.engine.startDeadlineCoordinator(s.ctx, restored)
	}
}

func (s *Server) deleteTaskArchive(job *pgdb.TaskArchive) error {
	if err := s.validateStoredArchive(job.ArchivePath); err != nil {
		return err
	}
	if strings.HasPrefix(job.ArchivePath, "s3://") {
		return s.deleteRemoteTaskArchive(job)
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "stage_package_delete", 35)
	stage, err := stageLocalArchiveDelete(s.m.dir, job)
	if err != nil {
		return err
	}
	if stage != nil {
		defer stage.dir.Close()
		defer stage.close()
	}
	_ = s.m.pg.UpdateTaskArchiveProgress(job.ID, "delete_metadata", 70)
	if err := s.m.pg.DeleteTaskArchiveStub(job.ID); err != nil {
		if stage != nil {
			return errors.Join(err, stage.rename(stage.staged, stage.original))
		}
		return err
	}
	if stage != nil {
		if err := stage.commit(); err != nil {
			log.Printf("[task-archive] archived task %d metadata deleted; stale package cleanup failed: %v", job.TaskID, err)
		}
	}
	return nil
}

func validateArchivePath(dataDir, candidate string) error {
	if strings.TrimSpace(candidate) == "" {
		return errors.New("archive package path is empty")
	}
	root, err := filepath.Abs(taskArchiveRoot(dataDir))
	if err != nil {
		return err
	}
	path, err := filepath.Abs(candidate)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("archive package path is outside the managed directory")
	}
	return nil
}

func (s *Server) listTaskArchives(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	result, err := s.m.pg.ListTaskArchives(r.URL.Query().Get("q"), r.URL.Query().Get("state"), page, size)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) getTaskArchive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid archive id")
		return
	}
	item, err := s.m.pg.GetTaskArchive(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if item == nil {
		writeErr(w, 404, "archive not found")
		return
	}
	writeJSON(w, 200, item)
}

func (s *Server) queueTaskArchive(w http.ResponseWriter, r *http.Request) {
	id, ok := canonicalTaskID(r.PathValue("id"))
	if !ok {
		writeErr(w, 400, "invalid task id")
		return
	}
	numeric, _ := strconv.ParseInt(id, 10, 64)
	item, err := s.m.pg.QueueTaskArchive(numeric)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	s.notifyTaskArchiveWorker()
	writeJSON(w, http.StatusAccepted, item)
}

func (s *Server) queueTaskArchiveRestore(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid archive id")
		return
	}
	item, err := s.m.pg.QueueTaskArchiveRestore(id)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	s.notifyTaskArchiveWorker()
	writeJSON(w, http.StatusAccepted, item)
}

func (s *Server) queueTaskArchiveDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid archive id")
		return
	}
	item, err := s.m.pg.QueueTaskArchiveDelete(id)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	s.notifyTaskArchiveWorker()
	writeJSON(w, http.StatusAccepted, item)
}

func (s *Server) queueTaskArchivesBatch(w http.ResponseWriter, r *http.Request) {
	var request archiveBatchRequest
	if err := decode(w, r, &request); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	parsed := normalizeBatchTaskIDs(request.TaskIDs)
	if len(parsed) == 0 {
		writeErr(w, 400, "task_ids cannot be empty")
		return
	}
	if len(parsed) > 100 {
		writeErr(w, 400, "at most 100 tasks can be processed at once")
		return
	}
	ids := make([]string, 0, len(parsed))
	items := make([]archiveBatchItem, 0, len(parsed))
	for _, item := range parsed {
		if !item.valid {
			items = append(items, archiveBatchItem{ID: item.id, Error: "invalid task id"})
			continue
		}
		ids = append(ids, item.id)
	}
	ids = s.orderLiveTaskArchiveBatch(ids)
	for _, id := range ids {
		numeric, _ := strconv.ParseInt(id, 10, 64)
		archive, err := s.m.pg.QueueTaskArchive(numeric)
		item := archiveBatchItem{ID: id, OK: err == nil, Queued: err == nil}
		if err != nil {
			item.Error = err.Error()
		} else {
			item.Archive = archive.ID
		}
		items = append(items, item)
	}
	s.notifyTaskArchiveWorker()
	writeJSON(w, http.StatusAccepted, map[string]any{"items": items})
}

func (s *Server) queueTaskArchiveActionBatch(w http.ResponseWriter, r *http.Request, action string) {
	var request archiveBatchRequest
	if err := decode(w, r, &request); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ids, err := normalizeArchiveIDs(request.ArchiveIDs)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ids = s.orderColdTaskArchiveBatch(ids, action == "restore")
	items := make([]archiveBatchItem, 0, len(ids))
	for _, id := range ids {
		var archive *pgdb.TaskArchive
		if action == "restore" {
			archive, err = s.m.pg.QueueTaskArchiveRestore(id)
		} else {
			archive, err = s.m.pg.QueueTaskArchiveDelete(id)
		}
		item := archiveBatchItem{ID: strconv.FormatInt(id, 10), Archive: id, OK: err == nil, Queued: err == nil}
		if err != nil {
			item.Error = err.Error()
		} else if archive != nil {
			item.Archive = archive.ID
		}
		items = append(items, item)
	}
	s.notifyTaskArchiveWorker()
	writeJSON(w, http.StatusAccepted, map[string]any{"items": items})
}

func (s *Server) restoreTaskArchivesBatch(w http.ResponseWriter, r *http.Request) {
	s.queueTaskArchiveActionBatch(w, r, "restore")
}

func (s *Server) deleteTaskArchivesBatch(w http.ResponseWriter, r *http.Request) {
	s.queueTaskArchiveActionBatch(w, r, "delete")
}

func normalizeArchiveIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, errors.New("archive_ids cannot be empty")
	}
	if len(ids) > 100 {
		return nil, errors.New("at most 100 archives can be processed at once")
	}
	seen := map[int64]bool{}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("invalid archive id %d", id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *Server) orderLiveTaskArchiveBatch(ids []string) []string {
	sources := map[string][]string{}
	for _, id := range ids {
		if task, ok := s.m.Task(id); ok {
			for _, sourceID := range task.lifecycleSnapshot().SourceTaskIDs {
				sources[id] = append(sources[id], strconv.FormatInt(sourceID, 10))
			}
		}
	}
	return topoTaskIDs(ids, sources, false)
}

func (s *Server) orderColdTaskArchiveBatch(ids []int64, restore bool) []int64 {
	taskToArchive := map[string]int64{}
	sources := map[string][]string{}
	var taskIDs []string
	for _, id := range ids {
		archive, err := s.m.pg.GetTaskArchive(id)
		if err != nil || archive == nil {
			continue
		}
		taskID := strconv.FormatInt(archive.TaskID, 10)
		taskToArchive[taskID] = id
		taskIDs = append(taskIDs, taskID)
		for _, sourceID := range archive.SourceTaskIDs {
			sources[taskID] = append(sources[taskID], strconv.FormatInt(sourceID, 10))
		}
	}
	orderedTasks := topoTaskIDs(taskIDs, sources, restore)
	ordered := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, taskID := range orderedTasks {
		id := taskToArchive[taskID]
		ordered = append(ordered, id)
		seen[id] = true
	}
	for _, id := range ids {
		if !seen[id] {
			ordered = append(ordered, id)
		}
	}
	return ordered
}

// topoTaskIDs orders source->dependent for restore and dependent->source for
// archive/delete. Cycles are impossible at creation, but stable fallback keeps a
// damaged database operable.
func topoTaskIDs(ids []string, sources map[string][]string, restore bool) []string {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	adjacency := map[string][]string{}
	indegree := map[string]int{}
	for id := range set {
		indegree[id] = 0
	}
	for dependent, sourceIDs := range sources {
		for _, source := range sourceIDs {
			if !set[dependent] || !set[source] {
				continue
			}
			from, to := dependent, source
			if restore {
				from, to = source, dependent
			}
			adjacency[from] = append(adjacency[from], to)
			indegree[to]++
		}
	}
	queue := []string{}
	for _, id := range ids {
		if indegree[id] == 0 {
			queue = append(queue, id)
		}
	}
	ordered := make([]string, 0, len(ids))
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		ordered = append(ordered, id)
		for _, next := range adjacency[id] {
			indegree[next]--
			if indegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	if len(ordered) != len(ids) {
		seen := map[string]bool{}
		for _, id := range ordered {
			seen[id] = true
		}
		for _, id := range ids {
			if !seen[id] {
				ordered = append(ordered, id)
			}
		}
	}
	return ordered
}

func writeArchiveError(w http.ResponseWriter, err error) {
	status := http.StatusConflict
	if errors.Is(err, pgdb.ErrTaskArchiveNotFound) {
		status = http.StatusNotFound
	} else if !errors.Is(err, pgdb.ErrTaskArchiveIneligible) &&
		!errors.Is(err, pgdb.ErrTaskArchiveQueued) &&
		!errors.Is(err, pgdb.ErrTaskArchiveDependent) &&
		!errors.Is(err, pgdb.ErrTaskArchiveState) &&
		!errors.Is(err, pgdb.ErrTaskArchiveDeleteBlocked) {
		status = http.StatusInternalServerError
	}
	writeErr(w, status, err.Error())
}
