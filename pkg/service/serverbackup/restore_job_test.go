package serverbackup

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service/aerospike"
	"github.com/aerospike/backup-go/models"
	"github.com/aerospike/backup-go/pkg/asinfo"
	infomodels "github.com/aerospike/backup-go/pkg/asinfo/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// completeStatus is the status of a restore job that completed and whose namespace is open.
var completeStatus = &infomodels.ResponseRestoreState{
	State: infomodels.RestoreStateComplete, NsState: infomodels.NamespaceStateNone,
}

const (
	fullID  = "261020T090111-aaaa"
	incr1ID = "261020T091111-bbbb"
	incr2ID = "261020T092111-cccc"
	// restoreJobID is the id the server restore job is started under.
	restoreJobID = "261105T094929-k9s5"
)

var (
	strictPolicy = model.RestorePolicy{Mode: model.RestoreModeStrict}
	fuzzyPolicy  = model.RestorePolicy{Mode: model.RestoreModeFuzzy}
)

func TestStartRestore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		policy        model.RestorePolicy
		backupIDs     []string
		wantBackupIDs string
		wantPolicy    infomodels.RestorePolicy
	}{
		{name: "strict chain", policy: strictPolicy, backupIDs: []string{fullID, incr1ID, incr2ID},
			wantBackupIDs: fullID + "," + incr1ID + "," + incr2ID, wantPolicy: infomodels.RestorePolicyStrict},
		{name: "strict single backup", policy: strictPolicy, backupIDs: []string{fullID},
			wantBackupIDs: fullID, wantPolicy: infomodels.RestorePolicyStrict},
		{name: "fuzzy chain", policy: fuzzyPolicy, backupIDs: []string{fullID, incr1ID},
			wantBackupIDs: fullID + "," + incr1ID, wantPolicy: infomodels.RestorePolicyFuzzy},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			// The restore starts with one command and then follows the job that command returned.
			infoClient := aerospike.NewMockInfoGetter(ctrl)
			gomock.InOrder(
				infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
						assert.Equal(t, tt.wantBackupIDs, request.BackupIDs)
						assert.Equal(t, "bar", request.Namespace)
						assert.Equal(t, "backups/routine", request.Path, "the routine's folder in the storage")
						assert.Equal(t, tt.wantPolicy, request.Policy)

						return restoreJobID, nil
					}),
				infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(completeStatus, nil),
			)

			backups := make([]model.BackupDetails, 0, len(tt.backupIDs))
			for _, id := range tt.backupIDs {
				backups = append(backups, chainBackup(id))
			}

			startAndWait(t, infoClient, tt.policy, backups...)
		})
	}
}

// TestStartRestore_Folder checks that the server is pointed at the folder of the backup's key,
// relative to the storage path.
func TestStartRestore_Folder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		storagePath string
		key         string
		wantPath    string
	}{
		{name: "routine folder", storagePath: "backups", key: "routine/" + fullID, wantPath: "backups/routine"},
		{name: "nested folder", storagePath: "backups", key: "exports/q4/" + fullID, wantPath: "backups/exports/q4"},
		{name: "storage root", storagePath: "backups", key: fullID, wantPath: "backups"},
		{name: "bucket root", key: fullID, wantPath: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			infoClient := aerospike.NewMockInfoGetter(ctrl)
			infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
					assert.Equal(t, tt.wantPath, request.Path)
					assert.Equal(t, fullID, request.BackupIDs)

					return restoreJobID, nil
				})
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(completeStatus, nil)

			backup := chainBackup(fullID)
			backup.Key = tt.key
			backup.Storage = &model.S3Storage{Bucket: "bucket", S3Region: "us-east-1", Path: tt.storagePath}

			startAndWait(t, infoClient, strictPolicy, backup)
		})
	}
}

func TestStartRestore_SkipsIndexesAndUDFs(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
			assert.Equal(t, new(true), request.NoIndexes)
			assert.Equal(t, new(true), request.NoUDFs)

			return restoreJobID, nil
		})
	infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(completeStatus, nil)

	policy := fuzzyPolicy
	policy.NoIndexes = new(true)
	policy.NoUdfs = new(true)

	startAndWait(t, infoClient, policy, chainBackup(fullID))
}

func TestStartRestore_FilterExpression(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
			assert.Equal(t, "kwOTUQKjYWdlGQ==", request.FilterExp)

			return restoreJobID, nil
		})
	infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(completeStatus, nil)

	policy := strictPolicy
	policy.FilterExpression = "kwOTUQKjYWdlGQ=="

	startAndWait(t, infoClient, policy, chainBackup(fullID))
}

// TestStartRestore_FuzzyOptions checks that the server gets the write options a fuzzy restore sets,
// and none it leaves unset.
func TestStartRestore_FuzzyOptions(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
			assert.Equal(t, 500, request.MaxInflight)
			assert.Equal(t, new(true), request.IgnoreRecordError)
			assert.Equal(t, new(false), request.ApplyMetadataLast)

			return restoreJobID, nil
		})
	infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(completeStatus, nil)

	policy := fuzzyPolicy
	policy.MaxInflight = new(500)
	policy.IgnoreRecordError = new(true)
	policy.ApplyMetadataLast = new(false)

	startAndWait(t, infoClient, policy, chainBackup(fullID))
}

// TestStartRestore_Retry checks that the server gets the retry settings that the policy of a fuzzy
// restore sets, and no others.
func TestStartRestore_Retry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		policy *model.RetryPolicy
		want   infomodels.RequestRestore
	}{
		{
			name: "every setting",
			policy: &model.RetryPolicy{
				BaseTimeout: new(1500 * time.Millisecond),
				Multiplier:  new(2.0),
				MaxRetries:  new(0),
			},
			want: infomodels.RequestRestore{
				RetryBaseIntervalMs: new(1500), RetryMultiplier: 2, RetryMaxAttempts: new(0),
			},
		},
		{
			name:   "only a multiplier",
			policy: &model.RetryPolicy{Multiplier: new(3.0)},
			want:   infomodels.RequestRestore{RetryMultiplier: 3},
		},
		{name: "no policy"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			infoClient := aerospike.NewMockInfoGetter(ctrl)
			infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, request *infomodels.RequestRestore) (string, error) {
					assert.Equal(t, tt.want.RetryBaseIntervalMs, request.RetryBaseIntervalMs)
					assert.InDelta(t, tt.want.RetryMultiplier, request.RetryMultiplier, 0)
					assert.Equal(t, tt.want.RetryMaxAttempts, request.RetryMaxAttempts)

					return restoreJobID, nil
				})
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", restoreJobID).Return(completeStatus, nil)

			policy := fuzzyPolicy
			policy.RetryPolicy = tt.policy
			startAndWait(t, infoClient, policy, chainBackup(fullID))
		})
	}
}

// TestStartRestore_StartRefused checks that a refused start fails the restore, explains a refusal
// for truncate state, and cleans nothing up, because a refused job never started.
func TestStartRestore_StartRefused(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		policy  model.RestorePolicy
		refusal string
		wantErr string
	}{
		{name: "strict", policy: strictPolicy, refusal: "refused",
			wantErr: "failed to start server restore: refused"},
		{name: "fuzzy", policy: fuzzyPolicy, refusal: "refused",
			wantErr: "failed to start server restore: refused"},
		{
			name:    "truncate state",
			policy:  strictPolicy,
			refusal: "ERROR:22:restore: ns=bar holds truncate state - see the log to clear it",
			wantErr: "clear it with the info command 'truncate-namespace-undo:namespace=bar'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			infoClient := aerospike.NewMockInfoGetter(ctrl)
			// The start returns the job id with every error. A refused job is not cleaned up.
			infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).Return(restoreJobID, errors.New(tt.refusal))

			_, err := startRestore(t.Context(), infoClient, tt.policy, []model.BackupDetails{chainBackup(fullID)}, discardLogger)
			require.ErrorContains(t, err, tt.wantErr)
			require.ErrorContains(t, err, tt.refusal)
		})
	}
}

// TestStartRestore_StartOutcomeUnknown checks that a start whose outcome is unknown releases the
// job it may have started: a strict job is aborted and its namespace opened, a fuzzy job is only
// aborted.
func TestStartRestore_StartOutcomeUnknown(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		policy model.RestorePolicy
		expect func(infoClient *aerospike.MockInfoGetter)
	}{
		{name: "strict", policy: strictPolicy, expect: func(infoClient *aerospike.MockInfoGetter) {
			expectRelease(infoClient, restoreJobID)
		}},
		{name: "fuzzy", policy: fuzzyPolicy, expect: func(infoClient *aerospike.MockInfoGetter) {
			infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", restoreJobID).Return(nil)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			// The server may have started the job even though the start failed.
			startErr := fmt.Errorf("%w: timeout", asinfo.ErrOutcomeUnknown)
			infoClient := aerospike.NewMockInfoGetter(ctrl)
			infoClient.EXPECT().StartRestore(gomock.Any(), gomock.Any()).Return(restoreJobID, startErr)
			tt.expect(infoClient)

			_, err := startRestore(t.Context(), infoClient, tt.policy, []model.BackupDetails{chainBackup(fullID)}, discardLogger)
			require.ErrorIs(t, err, asinfo.ErrOutcomeUnknown)
		})
	}
}

// newTestRestoreJob returns the restore job "job" of namespace bar.
func newTestRestoreJob(infoClient *aerospike.MockInfoGetter, mode model.RestoreMode) *restoreJob {
	return &restoreJob{infoClient: infoClient, namespace: "bar", serverJobID: "job", mode: mode, logger: discardLogger}
}

func TestRestoreJob_Wait_UntilNamespaceOpen(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	gomock.InOrder(
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
			State:   infomodels.RestoreStateComplete,
			NsState: infomodels.NamespaceStateOpening,
		}, nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(completeStatus, nil),
	)

	require.NoError(t, newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context()))
}

// TestRestoreJob_Wait_ClearsNamespace checks that a strict restore clears the storage of a node
// that reports it must be cleared, and then goes on waiting for the job.
func TestRestoreJob_Wait_ClearsNamespace(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	preparing := func(clearState infomodels.ClearState) *infomodels.ResponseRestoreState {
		return &infomodels.ResponseRestoreState{
			State: infomodels.RestoreStateActive, NsState: infomodels.NamespaceStatePreparing, Clear: clearState,
		}
	}

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	gomock.InOrder(
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(
			preparing(infomodels.ClearStateRequired), nil),
		infoClient.EXPECT().ClearRestoreStorage(gomock.Any(), "bar", "job").Return(nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(
			preparing(infomodels.ClearStateClearing), nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(completeStatus, nil),
	)

	require.NoError(t, newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context()))
}

// TestRestoreJob_Wait_AbortingJobIsNotCleared checks that a strict restore sends no clear for a
// node that asks for one while the job is aborting: the job would restore nothing into the
// cleared storage.
func TestRestoreJob_Wait_AbortingJobIsNotCleared(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	gomock.InOrder(
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
			State:   infomodels.RestoreStateAborting,
			NsState: infomodels.NamespaceStatePreparing,
			Clear:   infomodels.ClearStateRequired,
		}, nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(
			&infomodels.ResponseRestoreState{State: infomodels.RestoreStateAborted}, nil),
	)
	expectOpen(infoClient, "job")

	err := newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context())

	require.EqualError(t, err, "server restore job was aborted")
}

// TestRestoreJob_Wait_RecordsCounts checks that the job's status holds the record counts of the
// last status the server reported, without the records of partitions other nodes own, and counts
// the records the generation check kept out as fresher, not skipped.
func TestRestoreJob_Wait_RecordsCounts(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	gomock.InOrder(
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
			State: infomodels.RestoreStateActive, Total: 4, Applied: 3, Filtered: 1,
		}, nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
			State: infomodels.RestoreStateComplete, NsState: infomodels.NamespaceStateNone,
			Total: 20, Applied: 6, Filtered: 13, FilteredNotOurs: 10, GenerationSkipped: 2, Failed: 1,
			IgnoreRecordError: true,
		}, nil),
	)

	job := newTestRestoreJob(infoClient, model.RestoreModeFuzzy)
	require.NoError(t, job.Wait(t.Context()))

	assert.Equal(t,
		model.RestoreCounters{
			ReadRecords: 10, InsertedRecords: 6, SkippedRecords: 1, FresherRecords: 2, IgnoredRecords: 1,
		},
		job.Status().Counters)
}

// TestRestoreJob_Wait_Progress checks that the job reports its weight scaled by the server's
// percentage while it runs, and its whole weight once it is complete, whatever the last
// percentage was.
func TestRestoreJob_Wait_Progress(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	job := newTestRestoreJob(infoClient, model.RestoreModeFuzzy)
	job.weight = 0.5

	gomock.InOrder(
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(
			&infomodels.ResponseRestoreState{State: infomodels.RestoreStateActive, ProgressPct: 40}, nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").DoAndReturn(
			func(context.Context, string, string) (*infomodels.ResponseRestoreState, error) {
				assert.InDelta(t, 0.2, job.Status().Progress, 1e-9)

				return completeStatus, nil
			}),
	)

	require.NoError(t, job.Wait(t.Context()))

	assert.InDelta(t, 0.5, job.Status().Progress, 1e-9)
}

// TestRestoreJob_ProgressDoesNotFall checks that the job keeps the highest percentage the server
// has reported when a later status reports a lower one.
func TestRestoreJob_ProgressDoesNotFall(t *testing.T) {
	t.Parallel()

	job := newTestRestoreJob(nil, model.RestoreModeFuzzy)
	job.weight = 1

	job.storeCounts(&infomodels.ResponseRestoreState{ProgressPct: 60})
	job.storeCounts(&infomodels.ResponseRestoreState{ProgressPct: 40})

	assert.InDelta(t, 0.6, job.Status().Progress, 1e-9)
}

// TestRestoreJob_RecordsPerSecond checks that the job reports the server's rate of applied records.
func TestRestoreJob_RecordsPerSecond(t *testing.T) {
	t.Parallel()

	job := newTestRestoreJob(nil, model.RestoreModeFuzzy)
	job.storeCounts(&infomodels.ResponseRestoreState{State: infomodels.RestoreStateActive, RecsPerSec: 300})

	assert.Equal(t, &models.Metrics{RecordsPerSecond: 300}, job.Status().Metrics)
}

// TestRestoreJob_Wait_CompleteJobHasNoRate checks that a complete job reports no rate, though the
// server keeps reporting its last one.
func TestRestoreJob_Wait_CompleteJobHasNoRate(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
		State: infomodels.RestoreStateComplete, NsState: infomodels.NamespaceStateNone, RecsPerSec: 300,
	}, nil)

	job := newTestRestoreJob(infoClient, model.RestoreModeFuzzy)
	require.NoError(t, job.Wait(t.Context()))

	assert.Equal(t, &models.Metrics{}, job.Status().Metrics)
}

// TestRestoreJob_Wait_ReleasedJobHasNoRate checks that a job Wait gives up on while it runs
// reports no rate once Wait has released it.
func TestRestoreJob_Wait_ReleasedJobHasNoRate(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", "job").Return(nil)

	job := newTestRestoreJob(infoClient, model.RestoreModeFuzzy)
	job.storeCounts(&infomodels.ResponseRestoreState{State: infomodels.RestoreStateActive, RecsPerSec: 300})

	require.ErrorIs(t, job.Wait(ctx), context.Canceled)
	assert.Equal(t, &models.Metrics{}, job.Status().Metrics)
}

// TestRestoreJob_Wait_FailedWritesNotIgnored checks that the failed records of a job that did not
// tolerate them are not counted as ignored.
func TestRestoreJob_Wait_FailedWritesNotIgnored(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
		State: infomodels.RestoreStateFailed, Total: 3, Applied: 2, Failed: 1,
	}, nil)

	job := newTestRestoreJob(infoClient, model.RestoreModeFuzzy)
	require.ErrorContains(t, job.Wait(t.Context()), "server restore job failed")

	assert.Equal(t, model.RestoreCounters{ReadRecords: 3, InsertedRecords: 2}, job.Status().Counters)
}

// TestRestoreJob_Wait_EndedJobIsNotAborted checks that a job the server failed or aborted is not
// aborted again: a strict restore only opens its namespace, a fuzzy restore sends nothing more.
func TestRestoreJob_Wait_EndedJobIsNotAborted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		mode    model.RestoreMode
		status  *infomodels.ResponseRestoreState
		wantErr string
	}{
		{
			name:    "strict failed",
			mode:    model.RestoreModeStrict,
			status:  &infomodels.ResponseRestoreState{State: infomodels.RestoreStateFailed, ErrorReason: "s3 GET 403"},
			wantErr: "server restore job failed: s3 GET 403",
		},
		{
			name: "strict aborted",
			mode: model.RestoreModeStrict,
			status: &infomodels.ResponseRestoreState{
				State: infomodels.RestoreStateAborted, ErrorReason: "node left", AbortOrigin: infomodels.AbortOriginCluster,
			},
			wantErr: "server restore job was aborted (abort origin: cluster): node left",
		},
		{
			// No clear is sent: the job has ended and would restore nothing into the cleared storage.
			name: "strict failed while a node must be cleared",
			mode: model.RestoreModeStrict,
			status: &infomodels.ResponseRestoreState{
				State: infomodels.RestoreStateFailed, Clear: infomodels.ClearStateRequired,
			},
			wantErr: "server restore job failed",
		},
		{
			name:    "fuzzy failed",
			mode:    model.RestoreModeFuzzy,
			status:  &infomodels.ResponseRestoreState{State: infomodels.RestoreStateFailed},
			wantErr: "server restore job failed",
		},
		{
			name:    "fuzzy aborted",
			mode:    model.RestoreModeFuzzy,
			status:  &infomodels.ResponseRestoreState{State: infomodels.RestoreStateAborted},
			wantErr: "server restore job was aborted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			infoClient := aerospike.NewMockInfoGetter(ctrl)
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(tt.status, nil)
			if tt.mode == model.RestoreModeStrict {
				expectOpen(infoClient, "job")
			}

			err := newTestRestoreJob(infoClient, tt.mode).Wait(t.Context())

			require.ErrorContains(t, err, tt.wantErr)
			require.NotContains(t, err.Error(), "failed to abort")
			require.NotContains(t, err.Error(), "failed to open namespace")
		})
	}
}

// TestRestoreJob_Wait_ReleasesNamespace checks that a strict restore whose job is still running is
// released, whatever stopped the wait.
func TestRestoreJob_Wait_ReleasesNamespace(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status *infomodels.ResponseRestoreState
		// clearErr is the answer to the clear that the status asks for.
		clearErr error
		wantErr  string
	}{
		{
			name: "clear refused",
			status: &infomodels.ResponseRestoreState{
				NsState: infomodels.NamespaceStatePreparing, Clear: infomodels.ClearStateRequired,
			},
			clearErr: errors.New("refused"),
			wantErr:  "failed to clear namespace bar for server restore job: refused",
		},
		{
			name: "held by truncate state",
			status: &infomodels.ResponseRestoreState{
				NsState: infomodels.NamespaceStatePreparing, HeldReason: heldByTruncateState,
			},
			wantErr: "clear it with the info command 'truncate-namespace-undo:namespace=bar'",
		},
		{
			// The held node does not end by itself, so the job is released instead of waited for.
			name: "held by truncate state while another node aborts",
			status: &infomodels.ResponseRestoreState{
				State:      infomodels.RestoreStateAborting,
				NsState:    infomodels.NamespaceStatePreparing,
				HeldReason: heldByTruncateState,
			},
			wantErr: "clear it with the info command 'truncate-namespace-undo:namespace=bar'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			infoClient := aerospike.NewMockInfoGetter(ctrl)
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(tt.status, nil)
			if tt.clearErr != nil {
				infoClient.EXPECT().ClearRestoreStorage(gomock.Any(), "bar", "job").Return(tt.clearErr)
			}
			expectRelease(infoClient, "job")

			err := newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context())
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// TestRestoreJob_Wait_Canceled checks that a canceled strict restore is still released: the job
// keeps running on the server and keeps the namespace closed.
func TestRestoreJob_Wait_Canceled(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	expectRelease(infoClient, "job")

	require.ErrorIs(t, newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(ctx), context.Canceled)
}

// TestRestoreJob_Wait_FuzzyAbortsOnly checks that a fuzzy restore whose job is still running is
// aborted and that its namespace, which it never closed, is not opened.
func TestRestoreJob_Wait_FuzzyAbortsOnly(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	infoClient := aerospike.NewMockInfoGetter(ctrl)
	infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", "job").Return(nil)

	require.ErrorIs(t, newTestRestoreJob(infoClient, model.RestoreModeFuzzy).Wait(ctx), context.Canceled)
}

// TestRestoreJob_Wait_ObservedAgain checks that a job with no status for a while is not released.
func TestRestoreJob_Wait_ObservedAgain(t *testing.T) {
	t.Parallel()

	for _, statusErr := range statusReadErrors {
		t.Run(statusErr.Error(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				infoClient := aerospike.NewMockInfoGetter(gomock.NewController(t))
				gomock.InOrder(
					infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").
						Return(nil, statusErr).Times(pollsWithinTimeout),
					infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(completeStatus, nil),
				)

				require.NoError(t, newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context()))
			})
		})
	}
}

// TestRestoreJob_Wait_UnobservedJob checks that a job with no status for unobservedJobTimeout is
// released: restore-open is sent even though the abort failed, and its error names the command
// that opens the namespace.
func TestRestoreJob_Wait_UnobservedJob(t *testing.T) {
	t.Parallel()

	for _, statusErr := range statusReadErrors {
		t.Run(statusErr.Error(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				infoClient := aerospike.NewMockInfoGetter(gomock.NewController(t))
				gomock.InOrder(
					infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").
						Return(nil, statusErr).MinTimes(pollsUntilUnobserved).MaxTimes(pollsUntilUnobserved+1),
					infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", "job").Return(statusErr),
					infoClient.EXPECT().OpenRestore(gomock.Any(), "bar").Return(statusErr),
				)

				err := newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context())

				require.ErrorContains(t, err, "server restore job not observed for 10m0s: "+statusErr.Error())
				require.ErrorContains(t, err, "failed to abort server restore job")
				require.ErrorContains(t, err, "failed to open namespace bar after server restore job, if it stays "+
					"closed open it with the info command 'restore-open:namespace=bar': "+statusErr.Error())
			})
		})
	}
}

// notResumedStatus is the status of a strict restore that a node which restarted during it has
// not resumed.
var notResumedStatus = &infomodels.ResponseRestoreState{
	State: infomodels.RestoreStateActive, NsState: infomodels.NamespaceStatePreparing, Placeholder: true,
}

// TestRestoreJob_Wait_ResumedAfterRestart checks that a job is not released while a restarted node
// takes its time to resume it.
func TestRestoreJob_Wait_ResumedAfterRestart(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		infoClient := aerospike.NewMockInfoGetter(gomock.NewController(t))
		gomock.InOrder(
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").
				Return(notResumedStatus, nil).Times(pollsWithinTimeout),
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(completeStatus, nil),
		)

		require.NoError(t, newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context()))
	})
}

// TestRestoreJob_Wait_NeverResumed checks that a job no node resumes for unobservedJobTimeout, as
// after a restart of the whole cluster, is released, and that its namespace opens although the job
// never ends by itself.
func TestRestoreJob_Wait_NeverResumed(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		infoClient := aerospike.NewMockInfoGetter(gomock.NewController(t))
		gomock.InOrder(
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").
				Return(notResumedStatus, nil).MinTimes(pollsUntilUnobserved).MaxTimes(pollsUntilUnobserved+1),
			// The server answers ok to the abort of a job that no node runs.
			infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", "job").Return(nil),
			infoClient.EXPECT().OpenRestore(gomock.Any(), "bar").Return(nil),
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(notResumedStatus, nil),
			// The opened node ends the job, which is a status again.
			infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(
				&infomodels.ResponseRestoreState{
					State: infomodels.RestoreStateFailed, NsState: infomodels.NamespaceStateNone, Placeholder: true,
				}, nil),
		)

		err := newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(t.Context())

		require.EqualError(t, err, "server restore job not observed for 10m0s: "+errNotResumed.Error())
	})
}

// TestRestoreJob_Wait_NamespaceNotOpen checks that a cleanup whose namespace does not open within
// cleanupTimeout reports it.
func TestRestoreJob_Wait_NamespaceNotOpen(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		infoClient := aerospike.NewMockInfoGetter(gomock.NewController(t))
		infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", "job").Return(nil)
		infoClient.EXPECT().OpenRestore(gomock.Any(), "bar").Return(nil)
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", "job").Return(&infomodels.ResponseRestoreState{
			State: infomodels.RestoreStateAborting, NsState: infomodels.NamespaceStateRestoring,
		}, nil).MinTimes(1)

		err := newTestRestoreJob(infoClient, model.RestoreModeStrict).Wait(ctx)

		require.ErrorContains(t, err, "failed to open namespace bar after server restore job, if it stays closed open it "+
			"with the info command 'restore-open:namespace=bar': the namespace is not open on every node: "+
			"context deadline exceeded")
	})
}

// startAndWait starts the restore of the backups and waits for it to end without error.
func startAndWait(
	t *testing.T,
	infoClient *aerospike.MockInfoGetter,
	policy model.RestorePolicy,
	backups ...model.BackupDetails,
) {
	t.Helper()

	job, err := startRestore(t.Context(), infoClient, policy, backups, discardLogger)
	require.NoError(t, err)
	require.NoError(t, job.Wait(t.Context()))
}

// expectRelease expects the cleanup of a strict restore of namespace bar: abort the job, open the
// namespace at once, poll until it is open on the node that was still stopping.
func expectRelease(infoClient *aerospike.MockInfoGetter, jobID string) {
	gomock.InOrder(
		infoClient.EXPECT().AbortRestore(gomock.Any(), "bar", jobID).Return(nil),
		// restore-open takes only the namespace: a namespace has at most one restore job.
		infoClient.EXPECT().OpenRestore(gomock.Any(), "bar").Return(nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", jobID).Return(
			&infomodels.ResponseRestoreState{
				State: infomodels.RestoreStateAborting, NsState: infomodels.NamespaceStateRestoring,
			}, nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", jobID).Return(
			&infomodels.ResponseRestoreState{
				State: infomodels.RestoreStateAborted, NsState: infomodels.NamespaceStateNone,
			}, nil),
	)
}

// expectOpen expects the cleanup of a strict restore of namespace bar whose job the server ended:
// open the namespace, poll until it is open. The job is not aborted.
func expectOpen(infoClient *aerospike.MockInfoGetter, jobID string) {
	gomock.InOrder(
		infoClient.EXPECT().OpenRestore(gomock.Any(), "bar").Return(nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", jobID).Return(
			&infomodels.ResponseRestoreState{
				State: infomodels.RestoreStateFailed, NsState: infomodels.NamespaceStateFailed,
			}, nil),
		infoClient.EXPECT().GetRestoreStatus(gomock.Any(), "bar", jobID).Return(
			&infomodels.ResponseRestoreState{
				State: infomodels.RestoreStateFailed, NsState: infomodels.NamespaceStateNone,
			}, nil),
	)
}

// chainBackup returns the details of a strict backup of namespace bar, as the catalog lists it.
func chainBackup(backupID string) model.BackupDetails {
	return model.BackupDetails{
		BackupMetadata: model.BackupMetadata{Namespace: "bar", Consistency: model.BackupConsistencyStrict},
		Key:            backupKey("routine", backupID),
		Storage:        &model.S3Storage{Bucket: "bucket", S3Region: "us-east-1", Path: "backups"},
	}
}
