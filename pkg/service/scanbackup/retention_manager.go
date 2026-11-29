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

	// backupReads is read-locked by every restore and configuration retrieval. Retention
	// write-locks it for each backup it deletes, so it never deletes a backup that is being read,
	// however the reader names it, and a reader waits for at most one delete.
	backupReads *sync.RWMutex
	// runs lets one retention run at a time, so that one run waits for another to finish instead of
	// pausing on backupReads.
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

	fullBackups, err := e.catalog.GetBackups(ctx, service.NewFullBackupFilter(routine))
	if err != nil {
		return fmt.Errorf("failed to get full backups: %w", err)
	}

	timestamps := getTimestamps(fullBackups)
	if policy.FullBackups.Present {
		paused, err := e.deleteFullBackups(ctx, timestamps, policy.FullBackups.Value, routine, fullBackups)
		if err != nil {
			return fmt.Errorf("failed to delete excess full backups: %w", err)
		}
		if paused {
			return nil
		}
	}

	// Incremental backups cannot exist without their corresponding full backup.
	// If retention policy is not set for incremental (meaning keep all incrementals for existing fulls),
	// delete them based on full backups.
	effectiveIncrementalRetention := policy.IncrBackups.Or(policy.FullBackups)
	if effectiveIncrementalRetention.Present {
		_, err := e.deleteIncrementalBackups(ctx, timestamps, effectiveIncrementalRetention.Value, routine)
		if err != nil {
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
) (paused bool, err error) {
	if len(timestamps) <= retainCount {
		return false, nil
	}

	earliest := timestamps[len(timestamps)-retainCount]
	var errs error
	for _, b := range backups {
		if !b.Created.Before(earliest) {
			continue
		}
		deleted, err := e.tryDelete(ctx, routine, b.Key)
		if !deleted {
			return true, errs
		}
		errs = errors.Join(errs, err)
	}

	return false, errs
}

// deleteIncrementalBackups removes the incremental backups that fall outside the retention window.
func (e *backupRetentionManager) deleteIncrementalBackups(
	ctx context.Context, timestamps []time.Time, retainCount int, routine *model.BackupRoutine,
) (paused bool, err error) {
	if retainCount > 0 && len(timestamps) <= retainCount {
		return false, nil
	}
	filter := service.NewIncrementalBackupFilter(routine)
	if retainCount > 0 {
		filter = filter.WithToTime(timestamps[len(timestamps)-retainCount])
	}

	incrBackups, err := e.catalog.GetBackups(ctx, filter)
	if err != nil {
		return false, fmt.Errorf("failed to fetch incremental backups: %w", err)
	}

	var errs error
	for _, b := range incrBackups {
		deleted, err := e.tryDelete(ctx, routine, b.Key)
		if !deleted {
			return true, errs
		}
		errs = errors.Join(errs, err)
	}

	return false, errs
}

// tryDelete deletes the folder of the backup with the key, and reports false, deleting nothing,
// while a restore or a configuration retrieval holds backupReads. A restore is urgent and
// retention is not, so retention stops rather than wait: a waiting writer would also block every
// restore that starts after it.
func (e *backupRetentionManager) tryDelete(
	ctx context.Context, routine *model.BackupRoutine, key string,
) (deleted bool, err error) {
	if !e.backupReads.TryLock() {
		slog.Info("Paused retention: a restore or a configuration retrieval reads backups",
			attr.Routine(routine.Name))

		return false, nil // The next full backup deletes the rest.
	}
	defer e.backupReads.Unlock()

	if err := e.catalog.Delete(ctx, routine, extractBackupDirFromKey(key)); err != nil {
		return true, fmt.Errorf("failed to delete folder at %v: %w", key, err)
	}

	return true, nil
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
