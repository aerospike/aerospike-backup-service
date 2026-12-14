package serverbackup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/ptr"
	"github.com/aerospike/backup-go"
	"github.com/aerospike/backup-go/models"
	"github.com/aerospike/backup-go/pkg/asinfo"
	infomodels "github.com/aerospike/backup-go/pkg/asinfo/models"
)

// startRestore starts one server restore job that applies backups, the backups of one namespace
// oldest first, and returns the job to follow. The policy's mode selects a strict or a fuzzy
// restore.
func startRestore(
	ctx context.Context,
	infoClient backup.ServerBackupInfo,
	policy model.RestorePolicy,
	backups []model.BackupDetails,
	logger *slog.Logger,
) (*restoreJob, error) {
	// The backups of a chain share a folder. A backup's id is the id of the server job that wrote it.
	first := backups[0]
	folder, _ := splitBackupKey(first.Key)
	backupIDs := make([]string, 0, len(backups))
	for _, b := range backups {
		_, jobID := splitBackupKey(b.Key)
		backupIDs = append(backupIDs, jobID)
	}

	// The DTO layer rejects a namespace mapping, so the job restores into the backup's namespace.
	namespace := first.Namespace
	common, err := withStorage(infomodels.RequestCommon{
		Namespace: namespace,
		SetList:   strings.Join(policy.SetList, ","),
		FilterExp: policy.FilterExpression,
		NoIndexes: policy.NoIndexes,
		NoUDFs:    policy.NoUdfs,
	}, first.Storage, folder)
	if err != nil {
		return nil, err
	}

	// An unset limit is sent as zero. The info client leaves zero fields out of the command, so
	// the server uses its own default. The retry and write options are set only for a fuzzy
	// restore, because the DTO layer rejects them on a strict one.
	retry := policy.RetryPolicy
	jobID, err := infoClient.StartRestore(ctx, &infomodels.RequestRestore{
		RequestCommon:        common,
		BackupIDs:            strings.Join(backupIDs, ","),
		RestoreWorkerThreads: ptr.ValueOrZero(policy.Parallel),
		RestoreRPS:           ptr.ValueOrZero(policy.Tps),
		ExtraTTL:             int(ptr.ValueOrZero(policy.ExtraTTL)),
		// The server's restore policies have the names of the restore modes.
		Policy:              infomodels.RestorePolicy(policy.Mode),
		RetryBaseIntervalMs: retry.BaseTimeoutMsOrNil(),
		RetryMultiplier:     retry.MultiplierOrZero(),
		RetryMaxAttempts:    retry.MaxRetriesOrNil(),
		MaxInflight:         ptr.ValueOrZero(policy.MaxInflight),
		IgnoreRecordError:   policy.IgnoreRecordError,
		ApplyMetadataLast:   policy.ApplyMetadataLast,
	})

	job := &restoreJob{
		infoClient: infoClient, namespace: namespace, serverJobID: jobID, mode: policy.Mode, logger: logger,
	}
	if err != nil {
		startErr := fmt.Errorf("failed to start server restore: %w", explainRefusal(err, namespace))
		if !errors.Is(err, asinfo.ErrOutcomeUnknown) {
			return nil, startErr
		}

		// The server may have started the job even though the start failed.
		return nil, errors.Join(startErr, job.release(context.WithoutCancel(ctx)))
	}

	return job, nil
}

// restoreJob follows one server restore job from its start to its end. The restore manager
// registers it as the handler of the restore job it belongs to.
type restoreJob struct {
	infoClient  backup.ServerBackupInfo
	namespace   string
	serverJobID string
	mode        model.RestoreMode
	logger      *slog.Logger
	// The share of the whole restore job this server job is, from 0 to 1.
	weight float64
	// The record counts of the last status the server reported. Status reads them while Wait
	// polls.
	readRecords     atomic.Uint64
	insertedRecords atomic.Uint64
	skippedRecords  atomic.Uint64
	fresherRecords  atomic.Uint64
	ignoredRecords  atomic.Uint64
	// The rate of applied records the server last reported for the job, 0 once the job has ended.
	recsPerSec atomic.Uint64

	// Guards progress, which Status reads while Wait polls.
	mu sync.Mutex
	// How far this server job has got, from 0 to 1: the highest percentage the server has
	// reported, or 1 once the job is complete.
	progress float64
}

var _ service.RestoreHandler = (*restoreJob)(nil)

// Status returns the record counts the server last reported for the job. ReadRecords is the
// number of records the job has finished with: written, filtered or failed. InsertedRecords is
// the number it wrote, durable deletes included. SkippedRecords is the number it read but did not
// write for any reason but a newer live record, which FresherRecords counts. IgnoredRecords is the
// number whose write failed and which the server tolerated because of ignore-record-error.
// Metrics holds the rate of applied records only: the server reports no byte rate for a restore.
// Progress is the job's share of the whole restore, scaled by how far the job has got.
func (j *restoreJob) Status() model.RestoreRun {
	j.mu.Lock()
	defer j.mu.Unlock()

	return model.RestoreRun{
		Counters: model.RestoreCounters{
			ReadRecords:     j.readRecords.Load(),
			InsertedRecords: j.insertedRecords.Load(),
			SkippedRecords:  j.skippedRecords.Load(),
			FresherRecords:  j.fresherRecords.Load(),
			IgnoredRecords:  j.ignoredRecords.Load(),
		},
		Metrics:  &models.Metrics{RecordsPerSecond: j.recsPerSec.Load()},
		Progress: j.weight * j.progress,
	}
}

// storeCounts keeps the record counts, the rate and the progress of status. Every node reads every change
// segment and filters out the records of the partitions it does not own, so those are left out:
// each record counts once, on the node that owns it. A fuzzy restore also filters out the records whose live
// generation is not lower than the backup copy's: those are fresher, not skipped. Failed records
// are ignored only when the server tolerated them; otherwise they failed the job.
func (j *restoreJob) storeCounts(status *infomodels.ResponseRestoreState) {
	j.readRecords.Store(status.Total - status.FilteredNotOurs)
	j.insertedRecords.Store(status.Applied)
	j.skippedRecords.Store(status.Filtered - status.FilteredNotOurs - status.GenerationSkipped)
	j.fresherRecords.Store(status.GenerationSkipped)
	j.raiseProgress(status.ProgressPct / 100)
	if status.IgnoreRecordError {
		j.ignoredRecords.Store(status.Failed)
	}

	// The server keeps reporting the last rate of a job that has ended.
	if status.IsFinished() {
		j.recsPerSec.Store(0)
	} else {
		j.recsPerSec.Store(status.RecsPerSec)
	}
}

// raiseProgress records that the job has got as far as done, from 0 to 1. A lower value is
// ignored: the server's percentage falls when a node joins or leaves the cluster, and the
// progress of the job must not.
func (j *restoreJob) raiseProgress(done float64) {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.progress = max(j.progress, done)
}

// Wait polls the job until it is complete and the namespace is open to clients. When the server
// reports that the job has ended on every node, Wait only opens the namespace: there is nothing
// to abort. When the job is still running, because it is blocked, it had no status for
// unobservedJobTimeout, or ctx is canceled, Wait releases it. The cleanup does not use ctx,
// because a canceled job would otherwise keep running on the server.
func (j *restoreJob) Wait(ctx context.Context) error {
	status, err := j.poll(ctx, func(status *infomodels.ResponseRestoreState) (bool, error) {
		j.storeCounts(status)

		return j.advance(ctx, status)
	})
	// Nothing updates the rate from here on, and a job that is still running is released below.
	j.recsPerSec.Store(0)
	if err == nil {
		// The server's percentage may stay below 100 for a job that is complete.
		j.raiseProgress(1)

		return nil
	}

	// The status is nil when the wait ended without one: an unobserved job or a canceled ctx.
	if status != nil && status.IsFinished() {
		return errors.Join(err, j.releaseNamespace(context.WithoutCancel(ctx)))
	}

	return errors.Join(err, j.release(context.WithoutCancel(ctx)))
}

// advance handles one status of the job. It returns true once the job is complete and the server
// has opened the namespace to clients. It returns an error when the job failed, was aborted, or
// is blocked by truncate state.
//
// During a strict restore a node that still has data in the namespace reports that its storage
// must be cleared, and advance sends that clear. The failed, aborted and aborting cases come
// first on purpose: clearing storage for a job that is ending would erase data and restore
// nothing in its place.
func (j *restoreJob) advance(ctx context.Context, status *infomodels.ResponseRestoreState) (bool, error) {
	switch {
	case status.State == infomodels.RestoreStateFailed:
		return false, errJobEnded(restoreJobKind, j.serverJobID, "failed", status.AbortOrigin, status.ErrorReason)
	case status.State == infomodels.RestoreStateAborted:
		return false, errJobEnded(restoreJobKind, j.serverJobID, "was aborted", status.AbortOrigin, status.ErrorReason)
	case status.HeldReason == heldByTruncateState:
		return false, fmt.Errorf("server restore %s is held: %w", j.serverJobID, errTruncateState(j.namespace))
	case status.State == infomodels.RestoreStateAborting:
		return false, nil
	case status.Clear == infomodels.ClearStateRequired:
		if err := j.infoClient.ClearRestoreStorage(ctx, j.namespace, j.serverJobID); err != nil {
			return false, fmt.Errorf("failed to clear namespace %s for server restore %s: %w",
				j.namespace, j.serverJobID, err)
		}

		return false, nil
	default:
		// The job is complete before the server opens the namespace to clients.
		return status.State == infomodels.RestoreStateComplete && status.NsState == infomodels.NamespaceStateNone, nil
	}
}

// release cleans up after a job that is still running: it aborts the job and then releases the
// namespace. The namespace is released even when the abort fails, because a lost job, or one that
// ends by itself while the abort is sent, may refuse the abort and still keep the namespace closed.
func (j *restoreJob) release(ctx context.Context) error {
	return errors.Join(j.abort(ctx), j.releaseNamespace(ctx))
}

// releaseNamespace opens the namespace of a strict restore whose job has ended or is ending, with
// whatever the restore wrote, because a strict restore keeps it closed to clients. A fuzzy restore
// never closes the namespace, so there is nothing to open.
func (j *restoreJob) releaseNamespace(ctx context.Context) error {
	if j.mode == model.RestoreModeFuzzy {
		return nil
	}

	if err := j.openNamespace(ctx); err != nil {
		return fmt.Errorf("failed to open namespace %s after server restore %s, if it stays closed open it with "+
			"the info command 'restore-open:namespace=%s': %w", j.namespace, j.serverJobID, j.namespace, err)
	}

	return nil
}

func (j *restoreJob) abort(ctx context.Context) error {
	if err := j.infoClient.AbortRestore(ctx, j.namespace, j.serverJobID); err != nil {
		return fmt.Errorf("failed to abort server restore %s: %w", j.serverJobID, err)
	}

	return nil
}

// openNamespace sends restore-open and waits until the job has ended and the namespace is open on
// every node: up to cleanupTimeout for each. A node that is still stopping opens once it has stopped.
func (j *restoreJob) openNamespace(ctx context.Context) error {
	if err := j.infoClient.OpenRestore(ctx, j.namespace); err != nil {
		return err
	}

	pollCtx, cancel := context.WithTimeout(ctx, 2*cleanupTimeout)
	defer cancel()

	_, err := j.poll(pollCtx, func(status *infomodels.ResponseRestoreState) (bool, error) {
		// The merged namespace state is also NONE while some node is still READY.
		return status.IsFinished() && status.NsState == infomodels.NamespaceStateNone, nil
	})
	if err != nil {
		return fmt.Errorf("the namespace is not open on every node: %w", err)
	}

	return nil
}

// errNotResumed stands in for the status of a job that a restarted node reports as active without
// running it: the node resumes only once the cluster confirms the job.
var errNotResumed = errors.New("a node that restarted has not resumed the job")

// poll polls the job until settled reports that the wait is over, and returns the last status, as
// pollJob does. A job that is not resumed counts as having no status.
func (j *restoreJob) poll(
	ctx context.Context,
	settled func(*infomodels.ResponseRestoreState) (bool, error),
) (*infomodels.ResponseRestoreState, error) {
	fetch := func(ctx context.Context) (*infomodels.ResponseRestoreState, error) {
		status, err := j.infoClient.GetRestoreStatus(ctx, j.namespace, j.serverJobID)
		if err != nil {
			return nil, err
		}

		if status.Placeholder && status.State == infomodels.RestoreStateActive {
			return nil, errNotResumed
		}

		return status, nil
	}

	return pollJob(ctx, j.logger, restoreJobKind, j.serverJobID, fetch, settled)
}

// truncateStateRefusal is the text in the server's error when it refuses a strict restore because
// the namespace has truncate state. A truncate hides every record last updated before it.
// Restored records keep the update times they had in the backup, so the truncate would hide them.
const truncateStateRefusal = "holds truncate state"

// heldByTruncateState is the held-reason a node reports when a truncate was committed after the
// strict restore started. The node keeps the namespace in preparation and the job cannot go on.
const heldByTruncateState = "truncate-state-live"

// explainRefusal adds the remedy to a truncate-state refusal, whose own text only points to the
// server log.
func explainRefusal(err error, namespace string) error {
	if !strings.Contains(err.Error(), truncateStateRefusal) {
		return err
	}

	return fmt.Errorf("%w: %w", errTruncateState(namespace), err)
}

// errTruncateState tells the user how to clear the truncate state that blocks a strict restore
// into namespace.
func errTruncateState(namespace string) error {
	return fmt.Errorf("namespace %s holds truncate state, which would filter out the restored records: "+
		"clear it with the info command 'truncate-namespace-undo:namespace=%s', or "+
		"'truncate-undo:namespace=%s;set=<set>' for each truncated set the server log names, and retry",
		namespace, namespace, namespace)
}
