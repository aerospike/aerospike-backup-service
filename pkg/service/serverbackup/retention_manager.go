package serverbackup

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
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/optional"
)

// retentionManager deletes the server backups a routine's retention policy no longer keeps. It
// counts the full backups of each namespace on their own: a server backup holds one namespace,
// and the namespaces of a run need not share a creation time.
type retentionManager struct {
	catalog Catalog

	// backupReads is read-locked by every restore and configuration retrieval. Retention
	// write-locks it for each backup it deletes, so it never deletes a backup that is being read,
	// however the reader names it, and a reader waits for at most one delete.
	backupReads *sync.RWMutex
	// runs lets one retention run at a time, so that one run waits for another to finish instead of
	// pausing on backupReads.
	runs sync.Mutex
}

var _ service.BackupRetentionManager = (*retentionManager)(nil)

// NewRetentionManager returns the BackupRetentionManager of the server backup mode.
func NewRetentionManager(catalog Catalog, backupReads *sync.RWMutex) service.BackupRetentionManager {
	return &retentionManager{catalog: catalog, backupReads: backupReads}
}

func (m *retentionManager) ApplyRetention(ctx context.Context, routine *model.BackupRoutine) error {
	policy := routine.BackupPolicy.RetentionPolicy
	if policy.IsEmpty() {
		return nil
	}

	m.runs.Lock()
	defer m.runs.Unlock()

	backups, err := m.catalog.AllBackups(ctx, routine.Storage, routine.Name)
	if err != nil {
		return fmt.Errorf("failed to list the backups of routine %s: %w", routine.Name, err)
	}

	var errs error
	for _, backup := range expiredBackups(policy, backups) {
		// A restore is urgent and retention is not, so retention stops rather than wait: a
		// waiting writer would also block every restore that starts after it.
		if !m.backupReads.TryLock() {
			slog.Info("Paused retention: a restore or a configuration retrieval reads server backups",
				attr.Routine(routine.Name))

			return errs // The next full backup deletes the rest.
		}
		err := m.catalog.Delete(ctx, routine.Storage, backup.Key)
		m.backupReads.Unlock()
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("failed to delete server backup %s: %w", backup.Key, err))
		}
	}

	return errs
}

// expiredBackups returns the backups the policy no longer keeps.
func expiredBackups(policy *model.RetentionPolicy, backups []model.BackupDetails) []model.BackupDetails {
	fullTimes := make(map[string][]time.Time) // the creation times of each namespace's full backups
	for _, backup := range backups {
		if backup.BackupType() == model.BackupTypeFull {
			fullTimes[backup.Namespace] = append(fullTimes[backup.Namespace], backup.Created)
		}
	}

	// As in scan mode, full backups created at the same time count once.
	for namespace, times := range fullTimes {
		slices.SortFunc(times, time.Time.Compare)
		fullTimes[namespace] = slices.CompactFunc(times, time.Time.Equal)
	}

	return slices.DeleteFunc(slices.Clone(backups), func(backup model.BackupDetails) bool {
		return !isExpired(policy, backup, fullTimes[backup.Namespace])
	})
}

// isExpired reports whether the policy no longer keeps the backup. fullTimes holds the creation
// times of the full backups of the backup's namespace, oldest first.
func isExpired(policy *model.RetentionPolicy, backup model.BackupDetails, fullTimes []time.Time) bool {
	if backup.BackupType() == model.BackupTypeFull {
		oldest, exceeded := oldestKept(fullTimes, policy.FullBackups)

		return exceeded && backup.Created.Before(oldest)
	}

	// An incremental backup is of no use without its full backup, so by default the incremental
	// backups of the kept full backups are kept.
	count := policy.IncrBackups.Or(policy.FullBackups)
	if count.Present && count.Value == 0 {
		return true
	}

	oldest, exceeded := oldestKept(fullTimes, count)

	return exceeded && !backup.Created.After(oldest)
}

// oldestKept returns the earliest of the last count times in fullTimes, which is sorted oldest
// first. It reports false when the count keeps every full backup.
func oldestKept(fullTimes []time.Time, count optional.Optional[int]) (time.Time, bool) {
	if !count.Present || len(fullTimes) <= count.Value {
		return time.Time{}, false
	}

	return fullTimes[len(fullTimes)-count.Value], true
}
