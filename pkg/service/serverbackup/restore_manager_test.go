package serverbackup

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service/aerospike"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/collections"
	infomodels "github.com/aerospike/backup-go/pkg/asinfo/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// restoreManagerEnv is a restore manager over mocks of the catalog and the destination cluster.
type restoreManagerEnv struct {
	manager       service.RestoreManager
	catalog       *MockCatalog
	clientManager *aerospike.MockClientManager
	client        *aerospike.MockClient
	infoClient    *aerospike.MockInfoGetter
	// routineStorage holds the lock a restore shares with retention.
	routineStorage *collections.LockMap
}

func newRestoreManagerEnv(t *testing.T) *restoreManagerEnv {
	t.Helper()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	client := aerospike.NewMockClient(ctrl)
	client.EXPECT().InfoClient().Return(infoClient).AnyTimes()

	jobs := service.NewRestoreJobsHolder()

	clientManager := aerospike.NewMockClientManager(ctrl)
	catalog := NewMockCatalog(ctrl)
	routineStorage := &collections.LockMap{}

	return &restoreManagerEnv{
		manager:        NewRestoreManager(clientManager, jobs, catalog, routineStorage, NewRestoreValidator()),
		catalog:        catalog,
		clientManager:  clientManager,
		client:         client,
		infoClient:     infoClient,
		routineStorage: routineStorage,
	}
}

// expectBackups expects the routine's backups to be listed once, for a restore by time.
func (e *restoreManagerEnv) expectBackups(backups ...model.BackupDetails) {
	e.catalog.EXPECT().AllBackups(gomock.Any(), backups[0].Storage, "routine").Return(backups, nil)
}

// expectClient expects the destination cluster to be connected to once, and released.
func (e *restoreManagerEnv) expectClient() {
	e.clientManager.EXPECT().GetClient(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(e.client, nil)
	e.clientManager.EXPECT().Close(e.client)
}

// expectStart expects one restore job to start in the namespace for the backups with
// wantBackupIDs. The server answers the start with jobID and startErr.
func (e *restoreManagerEnv) expectStart(t *testing.T, namespace, wantBackupIDs, jobID string, startErr error) {
	t.Helper()

	e.infoClient.EXPECT().StartRestore(gomock.Any(), requestInNamespace(namespace)).DoAndReturn(
		func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
			assert.Equal(t, wantBackupIDs, request.BackupIDs)

			return jobID, startErr
		})
}

// expectRestore expects one restore job to start in the namespace for the backups with
// wantBackupIDs, and to complete.
func (e *restoreManagerEnv) expectRestore(t *testing.T, namespace, wantBackupIDs string) {
	t.Helper()

	e.expectStart(t, namespace, wantBackupIDs, restoreJobID, nil)
	e.infoClient.EXPECT().GetRestoreStatus(gomock.Any(), namespace, restoreJobID).Return(completeStatus, nil)
}

// waitForJob waits for the restore job to end and returns its status.
func (e *restoreManagerEnv) waitForJob(t *testing.T, jobID model.RestoreJobID) *model.RestoreJobStatus {
	t.Helper()

	var status *model.RestoreJobStatus
	require.Eventually(t, func() bool {
		var err error
		status, err = e.manager.JobStatus(jobID)
		require.NoError(t, err)

		return status.Status != model.RestoreRunning
	}, 10*time.Second, 50*time.Millisecond)

	return status
}

// requestInNamespace matches the request to start a restore job in the namespace.
func requestInNamespace(namespace string) gomock.Matcher {
	return gomock.Cond(func(request *infomodels.RequestRestore) bool { return request.Namespace == namespace })
}

// chainOf returns the chain of a full and an incremental backup of the namespace.
func chainOf(namespace string) (full, incremental model.BackupDetails) {
	fullTime := time.Date(2026, 10, 20, 9, 1, 11, 0, time.UTC)

	full = chainBackup(fullID)
	full.Namespace = namespace
	full.Created = fullTime

	incremental = chainBackup(incr1ID)
	incremental.Namespace = namespace
	incremental.Created = fullTime.Add(10 * time.Minute)
	incremental.From = fullTime

	return full, incremental
}

// restoreAfter returns a request to restore the routine to a time after the backup.
func restoreAfter(backup model.BackupDetails) *model.RestoreTimestampRequest {
	return &model.RestoreTimestampRequest{
		RoutineName: "routine",
		Storage:     backup.Storage,
		Time:        backup.Created.Add(time.Hour),
		Policy:      fuzzyPolicy,
	}
}

// TestRestoreManager_Restore checks that a backup is restored by path from any folder: a
// routine's, another one, or the root of the storage path.
func TestRestoreManager_Restore(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"routine/" + fullID, "exports/q4/" + fullID, fullID} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			env := newRestoreManagerEnv(t)

			backup := chainBackup(fullID)
			backup.Key = key
			env.catalog.EXPECT().GetBackup(gomock.Any(), backup.Storage, key).Return(backup, nil)
			env.expectClient()
			env.expectRestore(t, "bar", fullID)

			jobID := env.manager.Restore(restoreRequestOf(backup))

			assert.Equal(t, model.RestoreSuccess, env.waitForJob(t, jobID).Status)
		})
	}
}

func TestRestoreManager_Restore_Fails(t *testing.T) {
	t.Parallel()

	backup := chainBackup(fullID)
	failure := errors.New("refused")

	tests := []struct {
		name    string
		key     string
		expect  func(t *testing.T, env *restoreManagerEnv)
		wantErr string
	}{
		{
			name: "backup cannot be read",
			key:  backup.Key,
			expect: func(_ *testing.T, env *restoreManagerEnv) {
				env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).Return(model.BackupDetails{}, failure)
			},
			wantErr: fmt.Sprintf("failed to read server backup %s: refused", backup.Key),
		},
		{
			name: "cluster cannot be connected to",
			key:  backup.Key,
			expect: func(_ *testing.T, env *restoreManagerEnv) {
				env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).Return(backup, nil)
				env.clientManager.EXPECT().GetClient(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, failure)
			},
			wantErr: "refused",
		},
		{
			name: "server refuses the restore",
			key:  backup.Key,
			expect: func(t *testing.T, env *restoreManagerEnv) {
				t.Helper()

				env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).Return(backup, nil)
				env.expectClient()
				env.expectStart(t, "bar", fullID, "", failure)
			},
			wantErr: "failed to start server restore: refused",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := newRestoreManagerEnv(t)
			tt.expect(t, env)
			request := restoreRequestOf(backup)
			request.BackupDataPath = tt.key

			jobID := env.manager.Restore(request)

			status := env.waitForJob(t, jobID)
			assert.Equal(t, model.RestoreFailure, status.Status)
			require.EqualError(t, status.Error, tt.wantErr)
		})
	}
}

// TestRestoreManager_RestoreByTime checks that the chain of a namespace, its full backup and the
// incremental backup after it, is restored by one server job.
func TestRestoreManager_RestoreByTime(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	full, incremental := chainOf("bar")
	env.expectBackups(full, incremental)
	env.expectClient()
	env.expectRestore(t, "bar", fullID+","+incr1ID)

	jobID := env.manager.RestoreByTime(restoreAfter(incremental))

	assert.Equal(t, model.RestoreSuccess, env.waitForJob(t, jobID).Status)
}

// TestRestoreManager_RestoreByTime_NamespaceFails checks that a namespace that fails to restore
// fails the job and is named in its error, and that the other namespaces are still restored.
func TestRestoreManager_RestoreByTime_NamespaceFails(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	barFull, barIncremental := chainOf("bar")
	bazFull, bazIncremental := chainOf("baz")
	env.expectBackups(barFull, bazFull, barIncremental, bazIncremental)
	env.expectClient()
	env.expectStart(t, "bar", fullID+","+incr1ID, "", errors.New("refused"))
	env.expectRestore(t, "baz", fullID+","+incr1ID)

	jobID := env.manager.RestoreByTime(restoreAfter(barIncremental))

	status := env.waitForJob(t, jobID)
	assert.Equal(t, model.RestoreFailure, status.Status)
	require.EqualError(t, status.Error,
		"failed to restore routine routine, namespace bar by timestamp: failed to start server restore: refused")
}

// TestRestoreManager_RestoreByTime_ChainTooLong checks that a restore is refused before any job
// starts, and before the destination is connected to, when one namespace's chain is longer than
// the server restores in one job, even though the other namespace's chain is short.
func TestRestoreManager_RestoreByTime_ChainTooLong(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	barFull, barIncremental := chainOf("bar")
	bazFull, _ := chainOf("baz")
	// Each incremental starts where the previous one ended, so none covers another.
	bazIncrementals := make([]model.BackupDetails, model.MaxServerRestoreChain)
	from := bazFull.Created
	for i := range bazIncrementals {
		incremental := chainBackup(fmt.Sprintf("261020T09%04d-aaaa", i))
		incremental.Namespace = "baz"
		incremental.From = from
		incremental.Created = from.Add(time.Second)
		bazIncrementals[i] = incremental
		from = incremental.Created
	}

	env.expectBackups(append([]model.BackupDetails{barFull, bazFull, barIncremental}, bazIncrementals...)...)

	jobID := env.manager.RestoreByTime(restoreAfter(barIncremental))

	status := env.waitForJob(t, jobID)
	assert.Equal(t, model.RestoreFailure, status.Status)
	require.EqualError(t, status.Error,
		"restore chain of namespace baz has 33 backups, the server restores at most 32 in one job")
}

// TestRestoreManager_RestoreByTime_FuzzyBackup checks that a fuzzy backup restores by time in
// mode fuzzy when it is the only backup of its namespace's chain.
func TestRestoreManager_RestoreByTime_FuzzyBackup(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	full, _ := chainOf("bar")
	full.Consistency = model.BackupConsistencyFuzzy
	env.expectBackups(full)
	env.expectClient()
	env.expectRestore(t, "bar", fullID)

	jobID := env.manager.RestoreByTime(restoreAfter(full))

	assert.Equal(t, model.RestoreSuccess, env.waitForJob(t, jobID).Status)
}

// TestRestoreManager_RefusesBeforeAnyJob checks that a restore the server would refuse is refused
// before any job starts: a strict restore of a fuzzy backup, by path and by time, and a restore by
// time whose chain of a namespace holds a fuzzy full or incremental backup next to another backup,
// even though the other namespace's chain is strict.
func TestRestoreManager_RefusesBeforeAnyJob(t *testing.T) {
	t.Parallel()

	fuzzyFull, barIncremental := chainOf("bar")
	fuzzyFull.Consistency = model.BackupConsistencyFuzzy
	barFull, fuzzyIncremental := chainOf("bar")
	fuzzyIncremental.Consistency = model.BackupConsistencyFuzzy
	strictFull, strictIncremental := chainOf("baz")

	tests := []struct {
		name    string
		start   func(env *restoreManagerEnv) model.RestoreJobID
		wantErr string
	}{
		{
			name: "strict restore by path",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).Return(fuzzyFull, nil)
				env.expectClient()
				request := restoreRequestOf(fuzzyFull)
				request.Policy = strictPolicy

				return env.manager.Restore(request)
			},
			wantErr: "backup routine/" + fullID + ` is fuzzy, and mode "strict" restores strict backups only; ` +
				`restore it by path in mode "fuzzy"`,
		},
		{
			name: "strict restore by time",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.expectBackups(fuzzyFull)
				env.expectClient()
				request := restoreAfter(fuzzyFull)
				request.Policy = strictPolicy

				return env.manager.RestoreByTime(request)
			},
			wantErr: "backup routine/" + fullID + ` is fuzzy, and mode "strict" restores strict backups only; ` +
				`restore it by path in mode "fuzzy"`,
		},
		{
			name: "fuzzy restore by time of a chain with a fuzzy full backup",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.expectBackups(fuzzyFull, strictFull, barIncremental, strictIncremental)

				return env.manager.RestoreByTime(restoreAfter(barIncremental))
			},
			wantErr: "restore chain of namespace bar holds backup routine/" + fullID + ", which is fuzzy, and " +
				"the server restores more than one backup only when every one is strict",
		},
		{
			name: "fuzzy restore by time of a chain with a fuzzy incremental backup",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.expectBackups(barFull, strictFull, fuzzyIncremental, strictIncremental)

				return env.manager.RestoreByTime(restoreAfter(fuzzyIncremental))
			},
			wantErr: "restore chain of namespace bar holds backup routine/" + incr1ID + ", which is fuzzy, and " +
				"the server restores more than one backup only when every one is strict",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// The info client expects no call, so a job the manager starts fails the test.
			env := newRestoreManagerEnv(t)

			status := env.waitForJob(t, tt.start(env))

			assert.Equal(t, model.RestoreFailure, status.Status)
			require.EqualError(t, status.Error, tt.wantErr)
		})
	}
}

// TestRestoreManager_HoldsRoutineStorage checks that a restore read-locks its routine from its
// first catalog read until the server job ends, and releases it afterwards. A read lock lets
// restores of one routine run side by side.
func TestRestoreManager_HoldsRoutineStorage(t *testing.T) {
	t.Parallel()

	full, incremental := chainOf("bar")

	tests := []struct {
		name  string
		start func(env *restoreManagerEnv, locked func()) model.RestoreJobID
	}{
		{
			name: "by path",
			start: func(env *restoreManagerEnv, locked func()) model.RestoreJobID {
				env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, model.Storage, string) (model.BackupDetails, error) {
						locked()

						return full, nil
					})

				return env.manager.Restore(restoreRequestOf(full))
			},
		},
		{
			name: "by time",
			start: func(env *restoreManagerEnv, locked func()) model.RestoreJobID {
				env.catalog.EXPECT().AllBackups(gomock.Any(), full.Storage, "routine").DoAndReturn(
					func(context.Context, model.Storage, string) ([]model.BackupDetails, error) {
						locked()

						return []model.BackupDetails{full, incremental}, nil
					})

				return env.manager.RestoreByTime(restoreAfter(incremental))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := newRestoreManagerEnv(t)
			retention := env.routineStorage.Get("routine")
			locked := func() {
				if retention.TryLock() {
					retention.Unlock() // else a restore that locks later blocks on it
					assert.Fail(t, "the routine was not locked during the restore")
				}
				if assert.True(t, retention.TryRLock(), "the restore write-locked the routine") {
					retention.RUnlock()
				}
			}

			env.expectClient()
			env.infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).Return(restoreJobID, nil)
			env.infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).DoAndReturn(
				func(context.Context, string, string) (*infomodels.ResponseRestoreState, error) {
					locked()

					return completeStatus, nil
				})

			env.waitForJob(t, tt.start(env, locked))

			assert.True(t, retention.TryLock(), "the routine stayed locked after the restore")
		})
	}
}

// TestRestoreManager_WaitsForRetention checks that a restore that finds retention holding its
// routine reads the catalog only once retention lets go.
func TestRestoreManager_WaitsForRetention(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)
	backup := chainBackup(fullID)

	var read atomic.Bool
	env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, model.Storage, string) (model.BackupDetails, error) {
			read.Store(true)

			return backup, nil
		})
	env.expectClient()
	env.expectRestore(t, "bar", fullID)

	retention := env.routineStorage.Get("routine")
	retention.Lock()
	jobID := env.manager.Restore(restoreRequestOf(backup))

	assert.Never(t, read.Load, 200*time.Millisecond, 10*time.Millisecond, "the restore read during retention")
	retention.Unlock()

	assert.Equal(t, model.RestoreSuccess, env.waitForJob(t, jobID).Status)
}

// TestRestoreManager_CancelRestore checks that canceling a restore job aborts the server job
// that runs it.
func TestRestoreManager_CancelRestore(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	backup := chainBackup(fullID)
	env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).Return(backup, nil)
	env.expectClient()

	started := make(chan struct{})
	env.infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *infomodels.RequestRestore) (string, error) {
			close(started)

			return restoreJobID, nil
		})
	env.infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(
		&infomodels.ResponseRestoreState{State: infomodels.RestoreStateActive}, nil).AnyTimes()
	env.infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", restoreJobID).Return(nil)

	jobID := env.manager.Restore(restoreRequestOf(backup))
	<-started
	require.NoError(t, env.manager.CancelRestore(jobID))

	assert.Equal(t, model.RestoreCanceled, env.waitForJob(t, jobID).Status)
}

// restoreRequestOf returns a request for a fuzzy restore of the backup.
func restoreRequestOf(backup model.BackupDetails) *model.RestoreRequest {
	return &model.RestoreRequest{SourceStorage: backup.Storage, BackupDataPath: backup.Key, Policy: fuzzyPolicy}
}
