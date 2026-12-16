package service

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/internal/attr"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/ptr"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/timeutil"
	"golang.org/x/sync/semaphore"
)

// BackupOrchestrator runs one full or incremental backup of a routine, from admission
// through execution to completion handling and reporting.
type BackupOrchestrator interface {
	// Backup executes a full or incremental backup for the given routine snapshot.
	Backup(ctx context.Context, routine *model.BackupRoutine, now time.Time, backupType model.BackupType)
}

// backupOrchestrator runs backup operations for a routine.
type backupOrchestrator struct {
	registry          BackupStateRegistry
	completionHandler BackupCompletionHandler
	outcomeReporter   BackupReporter
	startController   StartController
	routineRunner     RoutineBackupRunner
	// slots limits the backups of all routines running at the same time.
	slots *semaphore.Weighted
}

var _ BackupOrchestrator = (*backupOrchestrator)(nil)

// NewBackupOrchestrator returns a BackupOrchestrator that runs at most maxConcurrentBackups
// backups at the same time, or any number when it is nil.
func NewBackupOrchestrator(
	registry BackupStateRegistry,
	completionHandler BackupCompletionHandler,
	reporter BackupReporter,
	startController StartController,
	backupRunner RoutineBackupRunner,
	maxConcurrentBackups *int,
) BackupOrchestrator {
	return &backupOrchestrator{
		registry:          registry,
		completionHandler: completionHandler,
		outcomeReporter:   reporter,
		startController:   startController,
		routineRunner:     backupRunner,
		slots:             semaphore.NewWeighted(int64(ptr.ValueOr(maxConcurrentBackups, math.MaxInt))),
	}
}

// Backup executes a full or incremental backup for the given routine snapshot.
func (p *backupOrchestrator) Backup(
	ctx context.Context,
	routine *model.BackupRoutine,
	now time.Time,
	backupType model.BackupType,
) {
	logger := slog.With(attr.Routine(routine.Name))
	release, err := p.startController.TryStart(routine, now, backupType)
	if err != nil {
		p.outcomeReporter.Report(routine.Name, backupType, 0, err, logger)
		return
	}
	defer release()

	startTime, err := p.waitForSlot(ctx, routine, now, backupType, logger)
	if err != nil {
		p.outcomeReporter.Report(routine.Name, backupType, 0, err, logger)
		return
	}
	defer p.slots.Release(1)

	duration, err := timeutil.MeasureDuration(func() error {
		return p.runBackupInternal(ctx, routine, startTime, backupType, logger)
	})

	p.outcomeReporter.Report(routine.Name, backupType, duration, err, logger)
}

// waitForSlot takes a slot for the backup and returns the time the backup starts at: now when a
// slot is free, the time a slot was freed when the backup had to queue for it. A queued backup
// is registered, so canceling the routine's backups takes it out of the queue.
func (p *backupOrchestrator) waitForSlot(
	ctx context.Context,
	routine *model.BackupRoutine,
	now time.Time,
	backupType model.BackupType,
	logger *slog.Logger,
) (time.Time, error) {
	if p.slots.TryAcquire(1) {
		return now, nil
	}

	logger.Info(string(backupType) + " backup queued")

	queueCtx, leaveQueue := context.WithCancel(ctx)
	defer leaveQueue()
	p.registry.BackupStarted(routine.Name, backupType, queuedBackup{leaveQueue: leaveQueue})
	// Drops the queue entry whichever way the wait ends; a run registers its own handler.
	defer p.registry.BackupFailed(routine.Name, backupType)

	if err := p.slots.Acquire(queueCtx, 1); err != nil {
		return time.Time{}, err
	}

	return time.Now().Truncate(time.Millisecond), nil
}

// queuedBackup stands in the registry for a backup that waits for a slot.
type queuedBackup struct {
	leaveQueue context.CancelFunc
}

var _ RoutineBackupHandler = queuedBackup{}

// Wait returns at once: nothing runs yet.
func (queuedBackup) Wait(context.Context) error { return nil }

// Cancel takes the backup out of the queue.
func (q queuedBackup) Cancel() { q.leaveQueue() }

// Status is nil: the backup has not started.
func (queuedBackup) Status() *model.BackupRun { return nil }

// runBackupInternal starts namespace backups, registers the aggregate handler, and runs completion hooks.
func (p *backupOrchestrator) runBackupInternal(
	ctx context.Context,
	routine *model.BackupRoutine,
	now time.Time,
	backupType model.BackupType,
	logger *slog.Logger,
) error {
	if backupType == model.BackupTypeIncremental {
		logger.Info(
			"incremental backup started",
			slog.Time("now", now),
			slog.String("incrMode", string(routine.BackupPolicy.GetIncrModeOrDefault())),
		)
	} else {
		logger.Info("full backup started", slog.Time("now", now))
	}

	runSpec := model.BackupRunSpec{
		Type:      backupType,
		StartTime: now,
		TimeBounds: model.TimeBounds{
			FromTime: p.backupFromTime(routine, backupType),
			ToTime:   p.backupToTime(routine, now),
		},
	}
	backupHandler, err := p.routineRunner.Run(ctx, routine, runSpec, logger)
	if err != nil {
		return err
	}
	p.registry.BackupStarted(routine.Name, backupType, backupHandler)

	if err = backupHandler.Wait(ctx); err != nil {
		p.completionHandler.OnFailure(routine, backupType)
		return fmt.Errorf("%s backup failed: %w", backupType, err)
	}

	p.completionHandler.OnSuccess(ctx, routine, backupType, now, logger)

	return nil
}

func (p *backupOrchestrator) backupToTime(routine *model.BackupRoutine, now time.Time) *time.Time {
	if routine.BackupPolicy.IsSealedOrDefault() {
		return &now
	}

	return nil
}

func (p *backupOrchestrator) backupFromTime(routine *model.BackupRoutine, backupType model.BackupType) *time.Time {
	if backupType == model.BackupTypeFull {
		return nil
	}

	lastRunTime := p.registry.GetRoutineState(routine).LastRunTime
	if routine.BackupPolicy.GetIncrModeOrDefault() == model.IncrModeCumulative {
		return lastRunTime.FullBackupTime()
	}

	return lastRunTime.LatestRun()
}
