package scanbackup

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/optional"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// TestRetentionManager_FullBackupsOnly
// tests that only full backups are deleted when only a full backup retention policy is set.
func TestRetentionManager_FullBackupsOnly(t *testing.T) {
	ctrl := gomock.NewController(t)

	catalog := NewMockBackupCatalog(ctrl)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		FullBackups: optional.Of(2),
	})

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	fullBackups := []model.BackupDetails{
		{
			Key:            "test-routine/backup/1000/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1000)},
		}, // to be deleted
		{
			Key:            "test-routine/backup/2000/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(2000)},
		}, // to be deleted
		{
			Key:            "test-routine/backup/3000/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(3000)},
		}, // to be deleted
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(4000)}}, // keep
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(5000)}}, // keep
	}
	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return(fullBackups, nil)

	// Expect deletion of the first 3 full backups (keep last 2)
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/backup/1000").Return(nil)
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/backup/2000").Return(nil)
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/backup/3000").Return(nil)

	// Expect calls to get incremental backups.
	catalog.EXPECT().GetBackups(t.Context(),
		service.NewIncrementalBackupFilter(routine).WithToTime(time.UnixMilli(4000))).
		Return([]model.BackupDetails{}, nil)

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_FullAndIncremental
// tests that when a full backup is deleted, its corresponding incremental backups are also deleted
// (even without incremental retention policy).
func TestRetentionManager_FullAndIncremental(t *testing.T) {
	ctrl := gomock.NewController(t)

	catalog := NewMockBackupCatalog(ctrl)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		FullBackups: optional.Of(1),
	})

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	fullBackups := []model.BackupDetails{
		{
			Key:            "test-routine/backup/1000/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1000)},
		}, // to be deleted
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(2000)}}, // keep
	}
	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return(fullBackups, nil)

	// Expect deletion of the first full backup
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/backup/1000").Return(nil)

	// Expect a call to get incrementals for the deleted full backup
	incrementals := []model.BackupDetails{
		{
			Key:            "test-routine/incremental/1100/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1100)},
		}, // to be deleted
		{
			Key:            "test-routine/incremental/1200/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1200)},
		}, // to be deleted
	}
	catalog.EXPECT().
		GetBackups(t.Context(), service.NewIncrementalBackupFilter(routine).WithToTime(time.UnixMilli(2000))).
		Return(incrementals, nil)

	// Expect deletion of the incrementals
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/incremental/1100").Return(nil)
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/incremental/1200").Return(nil)

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_IncrementalPolicy tests the incremental retention policy.
func TestRetentionManager_IncrementalPolicy(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		FullBackups: optional.Of(2),
		IncrBackups: optional.Of(1),
	})

	catalog := NewMockBackupCatalog(ctrl)

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	fullBackups := []model.BackupDetails{
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1000)}}, // keep
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(2000)}}, // keep
	}
	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return(fullBackups, nil)

	// Expect a call to get incrementals for the retained full backups
	incrementals := []model.BackupDetails{
		{
			Key:            "test-routine/incremental/1100/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1100)},
		}, // to be deleted
		{
			Key:            "test-routine/incremental/1200/data/ns1",
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1200)},
		}, // to be deleted
	}

	catalog.EXPECT().
		GetBackups(t.Context(), service.NewIncrementalBackupFilter(routine).WithToTime(time.UnixMilli(2000))).
		Return(incrementals, nil)

	// Expect deletion of the older incrementals
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/incremental/1100").Return(nil)
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/incremental/1200").Return(nil)

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_NoPolicy tests the case where no retention policy is defined.
func TestRetentionManager_NoPolicy(t *testing.T) {
	ctrl := gomock.NewController(t)

	catalog := NewMockBackupCatalog(ctrl) // Expects no calls

	routine := routineWithRetentionPolicy(nil)

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_NoneToDelete tests the case where the number of backups
// is less than or equal to the retention count.
func TestRetentionManager_NoneToDelete(t *testing.T) {
	ctrl := gomock.NewController(t)

	catalog := NewMockBackupCatalog(ctrl)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		FullBackups: optional.Of(5),
	})

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	fullBackups := []model.BackupDetails{
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(1000)}}, // keep
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(2000)}}, // keep
		{BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(3000)}}, // keep
	}
	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return(fullBackups, nil)

	// No Delete calls are expected

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_RetainZeroIncrementals
// tests the case where the retention count for incremental backups is 0: every completed
// incremental backup is deleted, one folder at a time.
func TestRetentionManager_RetainZeroIncrementals(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		IncrBackups: optional.Of(0),
	})

	catalog := NewMockBackupCatalog(ctrl)

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	// GetBackups is still called for full backups
	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return([]model.BackupDetails{}, nil)

	catalog.EXPECT().GetBackups(t.Context(), service.NewIncrementalBackupFilter(routine)).
		Return([]model.BackupDetails{
			{Key: "test-routine/incremental/1000/data/ns1"},
			{Key: "test-routine/incremental/2000/data/ns1"},
		}, nil)

	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/incremental/1000").Return(nil)
	catalog.EXPECT().Delete(t.Context(), routine, "test-routine/incremental/2000").Return(nil)

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// An incremental backup still being written has no metadata yet, so the catalog does not list it
// and retention must leave it alone: with concurrent-incremental one can be writing while
// retention runs right after a successful full backup.
func TestRetentionManager_RetainZeroIncrementalsKeepsTheIncrementalRoot(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		IncrBackups: optional.Of(0),
	})

	catalog := NewMockBackupCatalog(ctrl)
	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return([]model.BackupDetails{}, nil)
	catalog.EXPECT().GetBackups(t.Context(), service.NewIncrementalBackupFilter(routine)).
		Return([]model.BackupDetails{}, nil)

	// No Delete call at all: nothing has finished, and the root is never deleted as a whole.
	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_RestoreRunning checks that nothing is deleted while a restore of any
// backup holds backupReads.
func TestRetentionManager_RestoreRunning(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{
		FullBackups: optional.Of(1),
	})

	catalog := NewMockBackupCatalog(ctrl) // expects no Delete
	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).Return(scanFulls(1000, 2000), nil)

	backupReads := &sync.RWMutex{}
	retentionManager := NewBackupRetentionManager(catalog, backupReads)

	backupReads.RLock()
	defer backupReads.RUnlock()

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

// TestRetentionManager_RestoreDuringDelete checks that a restore that arrives while a backup is
// being deleted waits for that delete only, and that retention stops before the next backup.
func TestRetentionManager_RestoreDuringDelete(t *testing.T) {
	ctrl := gomock.NewController(t)
	routine := routineWithRetentionPolicy(&model.RetentionPolicy{FullBackups: optional.Of(1)})
	catalog := NewMockBackupCatalog(ctrl)
	backupReads := &sync.RWMutex{}

	catalog.EXPECT().GetBackups(t.Context(), service.NewFullBackupFilter(routine)).
		Return(scanFulls(1000, 2000, 3000), nil)
	restored := make(chan struct{})
	catalog.EXPECT().Delete(t.Context(), routine, routineName+"/backup/1000").DoAndReturn(
		func(context.Context, *model.BackupRoutine, string) error {
			go func() {
				backupReads.RLock()
				close(restored)
			}()
			assert.Never(t, func() bool { return isClosed(restored) }, 50*time.Millisecond, 5*time.Millisecond,
				"the restore read while a backup was being deleted")

			return nil
		})

	require.NoError(t, NewBackupRetentionManager(catalog, backupReads).ApplyRetention(t.Context(), routine))
	<-restored
	backupReads.RUnlock()
}

// scanFulls returns full backups of namespace ns1 created at the Unix milliseconds.
func scanFulls(millis ...int64) []model.BackupDetails {
	backups := make([]model.BackupDetails, 0, len(millis))
	for _, ms := range millis {
		backups = append(backups, model.BackupDetails{
			Key:            fmt.Sprintf("%s/backup/%d/data/ns1", routineName, ms),
			BackupMetadata: model.BackupMetadata{Created: time.UnixMilli(ms)},
		})
	}

	return backups
}

// isClosed reports whether ch is closed.
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// TestRetentionManager_OneRunAtATime checks that a run that finds another one deleting waits for
// it to finish instead of skipping.
func TestRetentionManager_OneRunAtATime(t *testing.T) {
	catalog := NewMockBackupCatalog(gomock.NewController(t))
	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})
	policy := &model.RetentionPolicy{FullBackups: optional.Of(1)}
	first, second := routineWithRetentionPolicy(policy), routineWithRetentionPolicy(policy)
	second.Name = "second"

	listing, release := make(chan struct{}), make(chan struct{})
	var secondListed atomic.Bool
	catalog.EXPECT().GetBackups(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, filter service.BackupFilter) ([]model.BackupDetails, error) {
			if filter.(*service.RoutineFilter).RoutineName() == first.Name {
				close(listing)
				<-release
			} else {
				secondListed.Store(true)
			}

			return nil, nil
		}).Times(2)

	done := make(chan error, 2)
	go func() { done <- retentionManager.ApplyRetention(t.Context(), first) }()
	<-listing
	go func() { done <- retentionManager.ApplyRetention(t.Context(), second) }()

	assert.Never(t, secondListed.Load, 100*time.Millisecond, 10*time.Millisecond,
		"the second run listed while the first one ran")
	close(release)

	require.NoError(t, <-done)
	require.NoError(t, <-done)
	assert.True(t, secondListed.Load(), "the second run skipped instead of waiting")
}

// TestRetentionManager_PolicyWithNilCounts
// tests the case where the retention policy is defined but both FullBackups and IncrBackups are nil.
func TestRetentionManager_PolicyWithNilCounts(t *testing.T) {
	ctrl := gomock.NewController(t)

	catalog := NewMockBackupCatalog(ctrl) // Expects no calls

	routine := routineWithRetentionPolicy(&model.RetentionPolicy{})

	retentionManager := NewBackupRetentionManager(catalog, &sync.RWMutex{})

	err := retentionManager.ApplyRetention(t.Context(), routine)
	require.NoError(t, err)
}

func routineWithRetentionPolicy(retentionPolicy *model.RetentionPolicy) *model.BackupRoutine {
	return &model.BackupRoutine{
		Name: routineName,
		BackupPolicy: &model.BackupPolicy{
			RetentionPolicy: retentionPolicy,
		},
	}
}
