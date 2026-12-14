package service

import (
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/backup-go/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCurrentBackupStatus(t *testing.T) {
	t.Parallel()

	metrics := &models.Metrics{RecordsPerSecond: 7}
	tests := map[string]struct {
		run                 model.BackupRun
		wantProgress        float64
		wantDone, wantTotal uint64
		wantMetrics         *models.Metrics
		wantServerJobs      []model.ServerBackupJob
		wantDuration        time.Duration
	}{
		"scan backup passes its counts through": {
			run: model.BackupRun{
				Progress: 0.4,
				Scan:     &model.ScanProgress{TotalRecords: 100, DoneRecords: 40, Metrics: metrics},
			},
			wantProgress: 0.4, wantDone: 40, wantTotal: 100, wantMetrics: metrics,
			wantDuration: 150 * time.Second,
		},
		"a server backup lists its jobs and throughput, sums the records they backed up and knows no total": {
			run: model.BackupRun{
				Progress: 0.4,
				Server: &model.ServerProgress{
					Jobs: []model.ServerBackupJob{
						{JobID: "job-bar", RecordsBackedUp: 30}, {JobID: "job-baz", RecordsBackedUp: 12},
					},
					Metrics: metrics,
				},
			},
			wantProgress: 0.4, wantDone: 42, wantMetrics: metrics,
			wantServerJobs: []model.ServerBackupJob{
				{JobID: "job-bar", RecordsBackedUp: 30}, {JobID: "job-baz", RecordsBackedUp: 12},
			},
			wantDuration: 150 * time.Second,
		},
		"a run with no scan counts no records": {
			run:          model.BackupRun{Progress: 0.4},
			wantProgress: 0.4, wantDuration: 150 * time.Second,
		},
		"progress and end time are capped while running": {
			run: model.BackupRun{
				Progress: 1,
				Scan:     &model.ScanProgress{TotalRecords: 10, DoneRecords: 10, Metrics: metrics},
			},
			wantProgress: 0.99, wantDone: 10, wantTotal: 10, wantMetrics: metrics,
			wantDuration: time.Minute * 100 / 99,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// A minute in: the end time is start + elapsed/progress. Taken here, not in the
			// parent, so a wait for a parallel slot does not skew the estimate.
			start := time.Now().Add(-time.Minute)
			run := tt.run
			run.StartTime = start
			handler := NewMockRoutineBackupHandler(gomock.NewController(t))
			handler.EXPECT().Status().Return(&run)

			job := currentBackupStatus(handler)

			require.NotNil(t, job)
			assert.Equal(t, tt.wantDone, job.DoneRecords)
			assert.Equal(t, tt.wantTotal, job.TotalRecords)
			assert.InDelta(t, tt.wantProgress, job.Progress, 1e-9)
			assert.Equal(t, start, job.StartTime)
			assert.Same(t, tt.wantMetrics, job.Metrics)
			assert.Equal(t, tt.wantServerJobs, job.ServerJobs)
			assert.Nil(t, job.FinishTime)
			require.NotNil(t, job.EstimatedEndTime)
			// Tolerance well under the 0.6s an uncapped estimate would add.
			assert.WithinDuration(t, start.Add(tt.wantDuration), *job.EstimatedEndTime, 100*time.Millisecond)
		})
	}
}

func TestCurrentBackupStatus_NotStarted(t *testing.T) {
	t.Parallel()

	handler := NewMockRoutineBackupHandler(gomock.NewController(t))
	handler.EXPECT().Status().Return(nil)

	assert.Nil(t, currentBackupStatus(handler))
}

func TestNewRunningJob(t *testing.T) {
	startTime := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	finishTime := startTime.Add(time.Hour)
	jobRunning := model.RestoreRunning

	t.Run("progress without a total", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, nil, 7, 0, 0.475, nil, jobRunning)

		assert.Equal(t, startTime, result.StartTime)
		assert.Equal(t, uint64(7), result.DoneRecords)
		assert.Zero(t, result.TotalRecords)
		assert.InDelta(t, 0.475, result.Progress, 1e-9)
		assert.True(t, result.EstimatedEndTime.After(startTime))
	})

	t.Run("success without a total", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, &finishTime, 0, 0, 0, nil, model.RestoreSuccess)

		assert.Equal(t, &finishTime, result.FinishTime)
		assert.InDelta(t, 1.0, result.Progress, 1e-9)
		assert.Nil(t, result.EstimatedEndTime)
	})

	t.Run("failure shows no progress", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, &finishTime, 50, 100, 0.5, nil, model.RestoreFailure)

		assert.Zero(t, result.Progress)
		assert.Nil(t, result.EstimatedEndTime)
	})

	t.Run("zero progress", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, nil, 0, 100, 0, nil, jobRunning)

		assert.Zero(t, result.DoneRecords)
		assert.Zero(t, result.Progress)
		assert.Equal(t, uint64(100), result.TotalRecords)
		assert.Nil(t, result.EstimatedEndTime) // too early to estimate
	})

	t.Run("50 percent completion", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, nil, 50, 100, 0.5, nil, jobRunning)

		assert.Equal(t, uint64(50), result.DoneRecords)
		assert.Equal(t, uint64(100), result.TotalRecords)
		assert.InDelta(t, 0.5, result.Progress, 0.01)
		assert.True(t, result.EstimatedEndTime.After(startTime)) // should be in the future
	})

	t.Run("completed job", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, &finishTime, 100, 100, 1, nil, jobRunning)

		assert.Equal(t, uint64(100), result.DoneRecords)
		assert.Equal(t, uint64(100), result.TotalRecords)
		assert.InDelta(t, 0.99, result.Progress, 0.01)
		assert.Equal(t, &finishTime, result.FinishTime)
	})

	t.Run("exceed 100%", func(t *testing.T) {
		result := NewRestoreRunningJob(startTime, nil, 110, 100, 1.1, nil, jobRunning)

		assert.Equal(t, uint64(110), result.DoneRecords)
		assert.Equal(t, uint64(100), result.TotalRecords)
		assert.InDelta(t, 0.99, result.Progress, 0.01)
	})
}

func TestDoneRestoreJobStatus(t *testing.T) {
	job := &restoreJob{
		status:       model.RestoreSuccess,
		totalRecords: 50,
	}

	status := job.buildStatus()

	require.NoError(t, status.Error)
	assert.NotNil(t, status.CurrentRestore)
	assert.InDelta(t, 1.0, status.CurrentRestore.Progress, 0.01)
	assert.Equal(t, model.RestoreSuccess, status.Status)
}
