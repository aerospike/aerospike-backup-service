package serverbackup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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

// expectHeldRestore expects one restore job to start in the namespace for the backups with
// wantBackupIDs, and to stay pct percent done until release is called. Then it completes.
func (e *restoreManagerEnv) expectHeldRestore(
	t *testing.T, namespace, wantBackupIDs string, pct float64,
) (release func()) {
	t.Helper()

	held := make(chan struct{})
	release = sync.OnceFunc(func() { close(held) })
	// A test that fails before it releases the job must not leave it waiting.
	t.Cleanup(release)

	e.expectStart(t, namespace, wantBackupIDs, restoreJobID, nil)
	gomock.InOrder(
		e.infoClient.EXPECT().GetRestoreStatus(gomock.Any(), namespace, restoreJobID).Return(
			&infomodels.ResponseRestoreState{State: infomodels.RestoreStateActive, ProgressPct: pct}, nil),
		e.infoClient.EXPECT().GetRestoreStatus(gomock.Any(), namespace, restoreJobID).DoAndReturn(
			func(context.Context, string, string) (*infomodels.ResponseRestoreState, error) {
				<-held

				return completeStatus, nil
			}),
	)

	return release
}

// requireProgress waits for the running restore job to report the progress want, from 0 to 1.
func (e *restoreManagerEnv) requireProgress(t *testing.T, jobID model.RestoreJobID, want float64) {
	t.Helper()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		status, err := e.manager.JobStatus(jobID)
		require.NoError(c, err)
		assert.InDelta(c, want, status.CurrentRestore.Progress, 1e-9)
	}, 10*time.Second, 50*time.Millisecond)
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

// chainWith returns a chain of namespace bar, oldest backup first: the full backup and an
// incremental backup for each further consistency, ten minutes apart.
func chainWith(consistencies ...model.BackupConsistency) []model.BackupDetails {
	fullTime := time.Date(2026, 10, 20, 9, 1, 11, 0, time.UTC)

	chain := make([]model.BackupDetails, len(consistencies))
	for i, consistency := range consistencies {
		created := fullTime.Add(time.Duration(i) * 10 * time.Minute)

		chain[i] = chainBackup(created.Format("060102T150405") + "-aaaa")
		chain[i].Created = created
		chain[i].Consistency = consistency
		if i > 0 {
			chain[i].From = chain[i-1].Created
		}
	}

	return chain
}

// idsOf returns the ids of the backups, joined as a restore job is sent them.
func idsOf(backups ...model.BackupDetails) string {
	ids := make([]string, len(backups))
	for i, b := range backups {
		_, ids[i] = splitBackupKey(b.Key)
	}

	return strings.Join(ids, ",")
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

// TestRestoreManager_RestoreByTime_Progress checks that each namespace weighs the same in the
// progress of a restore by time, and that the job that succeeded reports 100%.
func TestRestoreManager_RestoreByTime_Progress(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	barFull, barIncremental := chainOf("bar")
	bazFull, bazIncremental := chainOf("baz")
	env.expectBackups(barFull, bazFull, barIncremental, bazIncremental)
	env.expectClient()
	env.expectRestore(t, "bar", fullID+","+incr1ID)

	release := env.expectHeldRestore(t, "baz", fullID+","+incr1ID, 50)

	jobID := env.manager.RestoreByTime(restoreAfter(barIncremental))

	env.requireProgress(t, jobID, 0.75)
	release()

	status := env.waitForJob(t, jobID)
	assert.Equal(t, model.RestoreSuccess, status.Status)
	assert.InDelta(t, 1.0, status.CurrentRestore.Progress, 1e-9)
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
// starts, and before the destination is connected to, when one namespace's chain starts with more
// strict backups than the server restores in one job, even though the other namespace's chain is short.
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
		"restore chain of namespace baz starts with 33 strict backups, the server restores at most 32 in one job")
}

// TestFirstJobLen checks how many backups the first server restore job of a chain applies. S is a
// strict backup, U one of no recorded consistency, which counts as strict, F a fuzzy one and X one
// of a consistency ABS does not know.
func TestFirstJobLen(t *testing.T) {
	t.Parallel()

	consistencies := map[rune]model.BackupConsistency{
		'S': model.BackupConsistencyStrict, 'U': "", 'F': model.BackupConsistencyFuzzy, 'X': "eventual",
	}

	tests := []struct {
		chain string
		want  int
	}{
		{chain: "S", want: 1},
		{chain: "SSS", want: 3},
		{chain: "USU", want: 3},
		{chain: "F", want: 1},
		{chain: "FSS", want: 1},
		{chain: "SSF", want: 2},
		{chain: "SFSS", want: 1},
		{chain: "SSXS", want: 2},
	}

	for _, tt := range tests {
		t.Run(tt.chain, func(t *testing.T) {
			t.Parallel()

			backups := make([]model.BackupDetails, 0, len(tt.chain))
			for _, kind := range tt.chain {
				backups = append(backups, model.BackupDetails{
					BackupMetadata: model.BackupMetadata{Consistency: consistencies[kind]},
				})
			}

			assert.Equal(t, tt.want, firstJobLen(backups))
		})
	}
}

// TestCheckFirstJobs checks that only the first server restore job of a chain is held to the most
// backups the server restores in one job: the backups after it are a job each.
func TestCheckFirstJobs(t *testing.T) {
	t.Parallel()

	strict := func(n int) []model.BackupConsistency {
		return slices.Repeat([]model.BackupConsistency{model.BackupConsistencyStrict}, n)
	}
	fuzzy := func(n int) []model.BackupConsistency {
		return slices.Repeat([]model.BackupConsistency{model.BackupConsistencyFuzzy}, n)
	}

	tests := []struct {
		name    string
		chain   []model.BackupConsistency
		wantErr string
	}{
		{name: "as many strict backups as a job takes", chain: strict(model.MaxServerRestoreChain)},
		{name: "fuzzy backups after a full job", chain: append(strict(model.MaxServerRestoreChain), fuzzy(8)...)},
		{name: "a long chain of fuzzy backups", chain: fuzzy(model.MaxServerRestoreChain + 9)},
		{
			name:    "one strict backup too many",
			chain:   strict(model.MaxServerRestoreChain + 1),
			wantErr: "restore chain of namespace bar starts with 33 strict backups, the server restores at most 32 in one job",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			chain := chainWith(tt.chain...)

			err := checkFirstJobs(map[string]service.RestoreChain{"bar": {Full: chain[0], Incrementals: chain[1:]}})

			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

// TestRestoreManager_RestoreByTime_FuzzyBackup checks that a chain with a fuzzy backup restores
// by time in mode fuzzy with one server job after another: the strict backups before the fuzzy
// one in one job, then each backup in a job of its own. The jobs split the namespace's share of
// the progress evenly.
func TestRestoreManager_RestoreByTime_FuzzyBackup(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	chain := chainWith(model.BackupConsistencyStrict, model.BackupConsistencyStrict,
		model.BackupConsistencyFuzzy, model.BackupConsistencyStrict)
	env.expectBackups(chain...)
	env.expectClient()
	// Jobs that start in another order get the backups of another job, and fail the test.
	env.expectRestore(t, "bar", idsOf(chain[0], chain[1]))
	release := env.expectHeldRestore(t, "bar", idsOf(chain[2]), 50)
	env.expectRestore(t, "bar", idsOf(chain[3]))

	jobID := env.manager.RestoreByTime(restoreAfter(chain[3]))

	// The first of the three jobs is done and the second is half done.
	env.requireProgress(t, jobID, 0.5)
	release()

	assert.Equal(t, model.RestoreSuccess, env.waitForJob(t, jobID).Status)
}

// TestRestoreManager_RestoreByTime_JobFails checks that a chain restored by several server jobs
// stops at the job that fails, and that the error says how many backups are restored.
func TestRestoreManager_RestoreByTime_JobFails(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	chain := chainWith(model.BackupConsistencyStrict, model.BackupConsistencyStrict,
		model.BackupConsistencyFuzzy, model.BackupConsistencyStrict, model.BackupConsistencyStrict)
	env.expectBackups(chain...)
	env.expectClient()
	env.expectRestore(t, "bar", idsOf(chain[0], chain[1]))
	env.expectRestore(t, "bar", idsOf(chain[2]))
	env.expectStart(t, "bar", idsOf(chain[3]), "", errors.New("refused"))

	jobID := env.manager.RestoreByTime(restoreAfter(chain[4]))

	status := env.waitForJob(t, jobID)
	assert.Equal(t, model.RestoreFailure, status.Status)
	require.EqualError(t, status.Error, "failed to restore routine routine, namespace bar by timestamp: "+
		"restored 3 of the chain's backups, but not backup "+chain[3].Key+": failed to start server restore: refused")
}

// TestRestoreManager_RestoreByTime_Canceled checks that canceling a restore whose chain takes
// several server jobs aborts the running one and starts no other.
func TestRestoreManager_RestoreByTime_Canceled(t *testing.T) {
	t.Parallel()
	env := newRestoreManagerEnv(t)

	full, incremental := chainOf("bar")
	full.Consistency = model.BackupConsistencyFuzzy
	env.expectBackups(full, incremental)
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

	jobID := env.manager.RestoreByTime(restoreAfter(incremental))
	<-started
	require.NoError(t, env.manager.CancelRestore(jobID))

	assert.Equal(t, model.RestoreCanceled, env.waitForJob(t, jobID).Status)
}

// TestRestoreManager_RefusesBeforeAnyJob checks that a strict restore of a fuzzy backup, which the
// server would refuse, is refused before any job starts: by path, by time, and by time when the
// fuzzy backup is in the chain of one namespace and the other namespace's chain is strict.
func TestRestoreManager_RefusesBeforeAnyJob(t *testing.T) {
	t.Parallel()

	fuzzyFull, _ := chainOf("bar")
	fuzzyFull.Consistency = model.BackupConsistencyFuzzy
	barFull, fuzzyIncremental := chainOf("bar")
	fuzzyIncremental.Consistency = model.BackupConsistencyFuzzy
	strictFull, strictIncremental := chainOf("baz")

	refusal := func(backupID string) string {
		return "backup routine/" + backupID + ` is fuzzy, and mode "strict" restores strict backups only; ` +
			`restore it in mode "fuzzy"`
	}

	tests := []struct {
		name    string
		start   func(env *restoreManagerEnv) model.RestoreJobID
		wantErr string
	}{
		{
			name: "by path",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.catalog.EXPECT().GetBackup(gomock.Any(), gomock.Any(), gomock.Any()).Return(fuzzyFull, nil)
				request := restoreRequestOf(fuzzyFull)
				request.Policy = strictPolicy

				return env.manager.Restore(request)
			},
			wantErr: refusal(fullID),
		},
		{
			name: "by time",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.expectBackups(fuzzyFull)
				request := restoreAfter(fuzzyFull)
				request.Policy = strictPolicy

				return env.manager.RestoreByTime(request)
			},
			wantErr: refusal(fullID),
		},
		{
			name: "by time, with a strict chain in another namespace",
			start: func(env *restoreManagerEnv) model.RestoreJobID {
				env.expectBackups(barFull, strictFull, fuzzyIncremental, strictIncremental)
				request := restoreAfter(fuzzyIncremental)
				request.Policy = strictPolicy

				return env.manager.RestoreByTime(request)
			},
			wantErr: refusal(incr1ID),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// No client is expected, so a refused restore that connects to the cluster fails the test.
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
