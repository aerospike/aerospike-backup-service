package scanbackup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/internal/attr"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
)

type backupRetentionManager struct {
	catalog BackupCatalog

	// backupReads is read-locked by every restore and configuration retrieval. Retention deletes
	// only while it holds the write lock, so it never deletes a backup that is being read, however
	// the reader names it.
	backupReads *sync.RWMutex
	// runs lets one retention run at a time, so that one run waits for another to finish instead of
	// skipping on backupReads.
	runs sync.Mutex
}

var _ service.BackupRetentionManager = (*backupRetentionManager)(nil)

func NewBackupRetentionManager(
	catalog BackupCatalog,
	backupReads *sync.RWMutex,
) service.BackupRetentionManager {
	return &backupRetentionManager{
		catalog:     catalog,
		backupReads: backupReads,
	}
}

func (e *backupRetentionManager) ApplyRetention(ctx context.Context, routine *model.BackupRoutine) error {
	policy := routine.BackupPolicy.RetentionPolicy
	if policy.IsEmpty() {
		return nil // Retention policy is not enabled, do nothing.
	}

	e.runs.Lock()
	defer e.runs.Unlock()

	// A restore can run for hours, so retention skips rather than wait: a waiting writer would
	// block every restore that starts after it.
	if !e.backupReads.TryLock() {
		slog.Info("Skipped retention: a restore or a configuration retrieval reads backups",
			attr.Routine(routine.Name))

		return nil // The next full backup retries.
	}
	defer e.backupReads.Unlock()

	fullBackups, err := e.catalog.GetBackups(ctx, service.NewFullBackupFilter(routine))
	if err != nil {
		return fmt.Errorf("failed to get full backups: %w", err)
	}

	timestamps := getTimestamps(fullBackups)
	if policy.FullBackups.Present {
		if err := e.deleteFullBackups(ctx, timestamps, policy.FullBackups.Value, routine, fullBackups); err != nil {
			return fmt.Errorf("failed to delete excess full backups: %w", err)
		}
	}

	// Incremental backups cannot exist without their corresponding full backup.
	// If retention policy is not set for incremental (meaning keep all incrementals for existing fulls),
	// delete them based on full backups.
	effectiveIncrementalRetention := policy.IncrBackups.Or(policy.FullBackups)
	if effectiveIncrementalRetention.Present {
		if err := e.deleteIncrementalBackups(ctx, timestamps, effectiveIncrementalRetention.Value, routine); err != nil {
			return fmt.Errorf("failed to delete excess incremental backups: %w", err)
		}
	}

	return nil
}

func (e *backupRetentionManager) deleteFullBackups(
	ctx context.Context,
	timestamps []time.Time,
	retainCount int,
	routine *model.BackupRoutine,
	backups []model.BackupDetails,
) error {
	if len(timestamps) <= retainCount {
		return nil
	}

	earliest := timestamps[len(timestamps)-retainCount]
	var errs error
	for _, b := range backups {
		if !b.Created.Before(earliest) {
			continue
		}
		if err := e.catalog.Delete(ctx, routine, extractBackupDirFromKey(b.Key)); err != nil {
			errs = errors.Join(errs, fmt.Errorf("failed to delete folder at %v: %w", b.Key, err))
		}
	}

	return errs
}

// deleteIncrementalBackups removes the incremental backups that fall outside the retention window.
func (e *backupRetentionManager) deleteIncrementalBackups(
	ctx context.Context, timestamps []time.Time, retainCount int, routine *model.BackupRoutine,
) error {
	if retainCount > 0 && len(timestamps) <= retainCount {
		return nil
	}
	filter := service.NewIncrementalBackupFilter(routine)
	if retainCount > 0 {
		filter = filter.WithToTime(timestamps[len(timestamps)-retainCount])
	}

	incrBackups, err := e.catalog.GetBackups(ctx, filter)
	if err != nil {
		return fmt.Errorf("failed to fetch incremental backups: %w", err)
	}

	var errs error
	for _, b := range incrBackups {
		if err := e.catalog.Delete(ctx, routine, extractBackupDirFromKey(b.Key)); err != nil {
			errs = errors.Join(errs, fmt.Errorf("failed to delete folder at %v: %w", b.Key, err))
		}
	}

	return errs
}

func getTimestamps(backups []model.BackupDetails) []time.Time {
	timeSet := make(map[time.Time]struct{}, len(backups))

	for _, obj := range backups {
		timeSet[obj.Created] = struct{}{}
	}

	times := make([]time.Time, 0, len(timeSet))
	for t := range timeSet {
		times = append(times, t)
	}

	slices.SortFunc(times, func(a, b time.Time) int {
		return a.Compare(b)
	})

	return times
}
