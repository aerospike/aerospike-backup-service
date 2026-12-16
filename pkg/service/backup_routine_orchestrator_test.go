package service

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func testRoutine() *model.BackupRoutine {
	return &model.BackupRoutine{
		Name:          routineName,
		Storage:       &model.LocalStorage{Path: "test-path"},
		SourceCluster: &model.AerospikeCluster{},
		BackupPolicy: &model.BackupPolicy{
			RetryPolicy: &model.RetryPolicy{
				BaseTimeout: new(100 * time.Millisecond),
				MaxRetries:  new(1),
				Multiplier:  new(1.0),
			},
			WithClusterConfig: new(true),
		},
		IntervalCron: "@daily",
		Timezone:     model.NewServiceLocation("", nil),
		Namespaces:   []string{"ns1", "ns2"},
	}
}

// newBackupHandler returns the handle of a backup run that succeeds.
func newBackupHandler(ctrl *gomock.Controller) *MockRoutineBackupHandler {
	handler := NewMockRoutineBackupHandler(ctrl)
	handler.EXPECT().Wait(gomock.Any()).Return(nil)

	return handler
}

func TestRunFullBackupInternal_Success(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	now := time.Now()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)
	mockRunner := NewMockRoutineBackupRunner(ctrl)

	op := newBackupHandler(ctrl)

	mockRunner.EXPECT().Run(gomock.Any(), routine, gomock.Any(), gomock.Any()).Return(op, nil)
	mockRegistry.EXPECT().BackupStarted(routineName, model.BackupTypeFull, gomock.Any())
	mockCompletionHandler.EXPECT().
		OnSuccess(gomock.Any(), routine, model.BackupTypeFull, newTimeMatcher(now), gomock.Any())
	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, gomock.Any(), nil, gomock.Any())

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeFull)
}

func TestRunFullBackupInternal_SkipWhenBackupInProgress(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	now := time.Now()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)

	skipReason := errors.New("backup already running")
	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, skipReason)

	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, gomock.Any(), skipReason, gomock.Any())

	mockRunner := NewMockRoutineBackupRunner(ctrl)
	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeFull)
}

func TestRunFullBackupInternal_ClientConnectionFailure(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	now := time.Now()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)

	connectionError := errors.New("connection failed")
	mockRunner := NewMockRoutineBackupRunner(ctrl)
	mockRunner.EXPECT().Run(gomock.Any(), routine, gomock.Any(), gomock.Any()).Return(nil, connectionError)

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, gomock.Any(), connectionError, gomock.Any())

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeFull)
}

func TestRunFullBackupInternal_ContextCanceled(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	now := time.Now()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)

	mockRunner := NewMockRoutineBackupRunner(ctrl)
	mockRunner.EXPECT().Run(gomock.Any(), routine, gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, gomock.Any(), context.Canceled, gomock.Any())

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeFull)
}

func TestRunIncrementalBackup_Success(t *testing.T) {
	from := time.Unix(1700000000, 0)
	routineState := model.RoutineState{
		LastRunTime: model.NewFullBackupTime(from),
	}

	runIncrementalBackupSuccess(t, routineState, testRoutine())
}

func TestRunIncrementalBackup_Skip(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	now := time.Now()
	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)

	skipReason := errors.New("no previous full backup")
	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, skipReason)

	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeIncremental, gomock.Any(), skipReason, gomock.Any())

	mockRunner := NewMockRoutineBackupRunner(ctrl)
	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeIncremental)
}

func TestRunIncrementalBackup_ContextCanceled(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	now := time.Now()
	from := time.Unix(1700000001, 0)
	state := model.RoutineState{LastRunTime: model.NewFullBackupTime(from)}

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)

	mockRegistry.EXPECT().GetRoutineState(routine).Return(state).Times(1)

	mockRunner := NewMockRoutineBackupRunner(ctrl)
	mockRunner.EXPECT().Run(gomock.Any(), routine, gomock.Any(), gomock.Any()).
		Return(nil, context.DeadlineExceeded)

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	mockReporter.EXPECT().Report(
		routine.Name, model.BackupTypeIncremental, gomock.Any(),
		context.DeadlineExceeded, gomock.Any(),
	)

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeIncremental)
}

func TestRunIncrementalBackup_AllowConcurrentFull(t *testing.T) {
	from := time.Unix(1700000002, 0)
	routineState := model.RoutineState{
		Full:        &model.RunningJob{StartTime: time.Now()},
		LastRunTime: model.NewFullBackupTime(from),
	}

	routine := testRoutine()
	routine.BackupPolicy.ConcurrentIncremental = new(true)
	runIncrementalBackupSuccess(t, routineState, routine)
}

func TestRunIncrementalBackup_ConcurrentIncremental(t *testing.T) {
	from := time.Unix(1700000003, 0)
	routineState := model.RoutineState{
		Incremental: &model.RunningJob{StartTime: time.Now()},
		LastRunTime: model.NewFullBackupTime(from),
	}

	routine := testRoutine()
	routine.BackupPolicy.ConcurrentIncremental = new(true)
	runIncrementalBackupSuccess(t, routineState, routine)
}

func TestRunIncrementalBackup_CumulativeMode(t *testing.T) {
	fullTime := time.Unix(1700000000, 0)
	incrTime := time.Unix(1700000010, 0)
	routineState := model.RoutineState{
		LastRunTime: model.NewBackupTime(fullTime, incrTime),
	}

	routine := testRoutine()
	routine.BackupPolicy.IncrMode = model.IncrModeCumulative

	ctrl := gomock.NewController(t)

	now := time.Now()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)
	mockRunner := NewMockRoutineBackupRunner(ctrl)

	op := newBackupHandler(ctrl)

	mockRegistry.EXPECT().GetRoutineState(routine).Return(routineState).Times(1)
	mockRunner.EXPECT().Run(
		gomock.Any(),
		routine,
		gomock.AssignableToTypeOf(model.BackupRunSpec{}),
		gomock.Any(),
	).Do(func(_ context.Context, _ *model.BackupRoutine, spec model.BackupRunSpec, _ *slog.Logger) {
		assert.Equal(t, model.BackupTypeIncremental, spec.Type)
		assert.NotNil(t, spec.TimeBounds.FromTime)
		// For cumulative mode, FromTime should be the last full backup time, not the latest incremental
		assert.Equal(t, fullTime, *spec.TimeBounds.FromTime)
	}).Return(op, nil)

	mockRegistry.EXPECT().BackupStarted(routineName, model.BackupTypeIncremental, gomock.Any())
	mockCompletionHandler.EXPECT().OnSuccess(
		gomock.Any(),
		routine,
		model.BackupTypeIncremental,
		gomock.Any(),
		gomock.Any(),
	)
	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeIncremental, gomock.Any(), nil, gomock.Any())

	startController := NewMockStartController(ctrl)
	startController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, startController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeIncremental)
}

func runIncrementalBackupSuccess(t *testing.T, state model.RoutineState, routine *model.BackupRoutine) {
	t.Helper()
	ctrl := gomock.NewController(t)

	now := time.Now()
	fromTime := *state.LastRunTime.LatestRun()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)
	mockRunner := NewMockRoutineBackupRunner(ctrl)

	op := newBackupHandler(ctrl)

	mockRegistry.EXPECT().GetRoutineState(routine).Return(state).Times(1)
	mockRunner.EXPECT().Run(
		gomock.Any(),
		routine,
		gomock.AssignableToTypeOf(model.BackupRunSpec{}),
		gomock.Any(),
	).Do(func(_ context.Context, _ *model.BackupRoutine, spec model.BackupRunSpec, _ *slog.Logger) {
		assert.Equal(t, model.BackupTypeIncremental, spec.Type)
		assert.NotNil(t, spec.TimeBounds.FromTime)
		assert.Equal(t, fromTime, *spec.TimeBounds.FromTime)
	}).Return(op, nil)

	mockRegistry.EXPECT().BackupStarted(routineName, model.BackupTypeIncremental, gomock.Any())
	mockCompletionHandler.EXPECT().OnSuccess(
		gomock.Any(),
		routine,
		model.BackupTypeIncremental,
		gomock.Any(),
		gomock.Any(),
	)
	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeIncremental, gomock.Any(), nil, gomock.Any())

	startController := NewMockStartController(ctrl)
	startController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, startController, mockRunner, nil)

	p.Backup(t.Context(), routine, now, model.BackupTypeIncremental)
}

func TestBackup_QueuedUntilSlotIsFree(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	fireTime := time.Now().Add(-time.Hour)

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockCompletionHandler := NewMockBackupCompletionHandler(ctrl)
	mockReporter := NewMockBackupReporter(ctrl)
	mockRunner := NewMockRoutineBackupRunner(ctrl)
	op := newBackupHandler(ctrl)

	queued := make(chan struct{})
	gomock.InOrder(
		mockRegistry.EXPECT().
			BackupStarted(routineName, model.BackupTypeFull, gomock.AssignableToTypeOf(queuedBackup{})).
			Do(func(string, model.BackupType, RoutineBackupHandler) { close(queued) }),
		mockRegistry.EXPECT().BackupFailed(routineName, model.BackupTypeFull),
		mockRunner.EXPECT().Run(gomock.Any(), routine, gomock.Any(), gomock.Any()).
			Do(func(_ context.Context, _ *model.BackupRoutine, spec model.BackupRunSpec, _ *slog.Logger) {
				// The run is stamped with the time it left the queue, not the time it was due.
				assert.WithinDuration(t, time.Now(), spec.StartTime, time.Minute)
			}).
			Return(op, nil),
		mockRegistry.EXPECT().BackupStarted(routineName, model.BackupTypeFull, op),
	)
	mockCompletionHandler.EXPECT().
		OnSuccess(gomock.Any(), routine, model.BackupTypeFull, gomock.Any(), gomock.Any())
	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, gomock.Any(), nil, gomock.Any())

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	p := NewBackupOrchestrator(
		mockRegistry, mockCompletionHandler, mockReporter, mockStartController, mockRunner, new(1))
	slots := p.(*backupOrchestrator).slots
	require.True(t, slots.TryAcquire(1)) // another backup holds the only slot

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Backup(t.Context(), routine, fireTime, model.BackupTypeFull)
	}()

	<-queued
	slots.Release(1)
	<-done

	assert.True(t, slots.TryAcquire(1), "the finished backup gives its slot back")
}

func TestBackup_CanceledWhileQueued(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()

	mockRegistry := NewMockBackupStateRegistry(ctrl)
	mockRegistry.EXPECT().
		BackupStarted(routineName, model.BackupTypeFull, gomock.Any()).
		Do(func(_ string, _ model.BackupType, handler RoutineBackupHandler) { handler.Cancel() })
	mockRegistry.EXPECT().BackupFailed(routineName, model.BackupTypeFull)

	mockReporter := NewMockBackupReporter(ctrl)
	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, time.Duration(0), context.Canceled, gomock.Any())

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	p := NewBackupOrchestrator(
		mockRegistry,
		NewMockBackupCompletionHandler(ctrl),
		mockReporter,
		mockStartController,
		NewMockRoutineBackupRunner(ctrl), // never asked to run
		new(1),
	)
	slots := p.(*backupOrchestrator).slots
	require.True(t, slots.TryAcquire(1)) // another backup holds the only slot

	p.Backup(t.Context(), routine, time.Now(), model.BackupTypeFull)

	assert.False(t, slots.TryAcquire(1), "a backup that left the queue holds no slot")
}

// TestBackup_RoutineCancelReachesQueuedBackup runs the queue against the real registry: canceling
// the routine's backups is what the cancel and disable endpoints do.
func TestBackup_RoutineCancelReachesQueuedBackup(t *testing.T) {
	ctrl := gomock.NewController(t)

	routine := testRoutine()
	registry := newTestBackupStateRegistry(NewMockHistoryManager(ctrl), &model.Config{})

	mockReporter := NewMockBackupReporter(ctrl)
	mockReporter.EXPECT().
		Report(routine.Name, model.BackupTypeFull, time.Duration(0), context.Canceled, gomock.Any())

	mockStartController := NewMockStartController(ctrl)
	mockStartController.EXPECT().TryStart(gomock.Any(), gomock.Any(), gomock.Any()).Return(func() {}, nil)

	p := NewBackupOrchestrator(
		registry,
		NewMockBackupCompletionHandler(ctrl),
		mockReporter,
		mockStartController,
		NewMockRoutineBackupRunner(ctrl), // never asked to run
		new(1),
	)
	require.True(t, p.(*backupOrchestrator).slots.TryAcquire(1)) // another backup holds the only slot

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Backup(t.Context(), routine, time.Now(), model.BackupTypeFull)
	}()

	// The cancel is repeated until it finds the backup in the queue.
	require.Eventually(t, func() bool {
		registry.Cancel(routine.Name)

		select {
		case <-done:
			return true
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond)

	tracker, _ := registry.trackers.Load(routine.Name)
	assert.Empty(t, tracker.handlers, "the queue entry is gone")
}
