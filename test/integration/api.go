//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// backupsURL is the ad-hoc backup endpoint of the routine baseConfig creates: POST
// runs a backup of that type now, GET lists the ones that exist.
func (e *env) backupsURL(backupType model.BackupType) string {
	return e.routineBackupsURL(routineName, backupType)
}

// routineBackupsURL is backupsURL for the routine named routine.
func (e *env) routineBackupsURL(routine string, backupType model.BackupType) string {
	return fmt.Sprintf("%s/v1/backups/%s/%s", e.baseURL, backupType, routine)
}

// triggerFullBackup asks ABS to run a full backup now.
func (s *Suite) triggerFullBackup(e *env) {
	s.triggerBackup(e, model.BackupTypeFull)
}

// triggerIncrementalBackup asks ABS to run an incremental backup now.
func (s *Suite) triggerIncrementalBackup(e *env) {
	s.triggerBackup(e, model.BackupTypeIncremental)
}

// waitForFullBackup polls until the full backup triggerFullBackup started is
// listed, and returns it. It fails as soon as a full backup failure is counted in
// the metrics.
func (s *Suite) waitForFullBackup(e *env) dto.BackupDetails {
	return s.waitForNewBackup(e, model.BackupTypeFull)
}

// waitForIncrementalBackup polls until the incremental backup
// triggerIncrementalBackup started is listed, and returns it. It fails as soon as an
// incremental backup failure is counted in the metrics.
func (s *Suite) waitForIncrementalBackup(e *env) dto.BackupDetails {
	return s.waitForNewBackup(e, model.BackupTypeIncremental)
}

// defaultRestoreRequest restores the backup at key from the baseConfig storage into
// the baseConfig cluster.
func defaultRestoreRequest(key string) dto.RestoreRequest {
	return dto.RestoreRequest{
		DestinationClusterConfig: dto.DestinationClusterConfig{
			Name: clusterName,
		},
		StorageConfig: dto.StorageConfig{
			Name: storageName,
		},
		Policy:         &dto.RestorePolicy{},
		BackupDataPath: dto.Path(key),
	}
}

// restoreByPath runs request through POST /v1/restore/full and waits for the job
// to succeed.
func (s *Suite) restoreByPath(e *env, request dto.RestoreRequest) dto.RestoreJobStatus {
	return s.restore(e, e.baseURL+"/v1/restore/full", request)
}

// restoreByTimestamp restores the baseConfig routine's backups up to timestamp into
// the baseConfig cluster through POST /v1/restore/timestamp, and waits for the job
// to succeed.
func (s *Suite) restoreByTimestamp(e *env, timestamp time.Time) dto.RestoreJobStatus {
	return s.restore(e, e.baseURL+"/v1/restore/timestamp", dto.RestoreTimestampRequest{
		DestinationClusterConfig: dto.DestinationClusterConfig{
			Name: clusterName,
		},
		Policy:  &dto.TimestampRestorePolicy{},
		Time:    timestamp.UnixMilli(),
		Routine: routineName,
	})
}

// triggerBackup records when the newest listed backup of backupType was created,
// then starts one.
//
// That time is what waitForNewBackup waits to be passed. Storage may already hold
// backups of the same routine (a bucket shared by several subtests), and retention
// may delete some as new ones land, so neither a fixed count nor "one more than
// before" identifies the backup just started; being created after the newest one
// listed does.
func (s *Suite) triggerBackup(e *env, backupType model.BackupType) {
	e.newestBeforeTrigger[backupType] = s.newestBackupCreated(e, backupType)
	e.successesBeforeTrigger[backupType] = s.metricBackupSuccessEventCount(e, backupType)
	e.failuresBeforeTrigger[backupType] = int(s.metricBackupEventCount(e, backupType, outcomeFailure))

	status, body := s.do(e, http.MethodPost, e.backupsURL(backupType), nil)
	s.Require().Equal(http.StatusAccepted, status, "trigger %s backup: %s", backupType, body)
}

func (s *Suite) getBackups(e *env, backupType model.BackupType) []dto.BackupDetails {
	return s.getRoutineBackups(e, routineName, backupType)
}

// getRoutineBackups lists the backups of backupType of the routine named routine.
func (s *Suite) getRoutineBackups(e *env, routine string, backupType model.BackupType) []dto.BackupDetails {
	status, body := s.do(e, http.MethodGet, e.routineBackupsURL(routine, backupType), nil)
	s.Require().Equal(http.StatusOK, status, "list %s backups: %s", backupType, body)

	var backups []dto.BackupDetails
	s.Require().NoError(decoder.Deserialize(&backups, bytes.NewReader(body), decoder.JSON))

	return backups
}

// waitForNewBackup polls until a backup of backupType created after the newest one
// listed at the last trigger appears, and returns it.
func (s *Suite) waitForNewBackup(e *env, backupType model.BackupType) dto.BackupDetails {
	after := e.newestBeforeTrigger[backupType]
	previousFailures := e.failuresBeforeTrigger[backupType]

	var newest dto.BackupDetails

	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		s.Require().Equal(previousFailures, int(s.metricBackupEventCount(e, backupType, outcomeFailure)),
			"%s backup failed", backupType)

		backups := s.getBackups(e, backupType)
		if len(backups) == 0 {
			return false
		}

		newest = backups[len(backups)-1] // listings are sorted by creation time

		return newest.Created.After(after)
	})
	s.Require().True(ok, "routine %q listed no %s backup created after %s within %s",
		routineName, backupType, after, backupTimeout)

	return newest
}

// waitForRoutineBackupAfter polls until the routine named routine lists a full backup created
// after `after`, such as one the scheduler started, and returns it.
func (s *Suite) waitForRoutineBackupAfter(e *env, routine string, after time.Time) dto.BackupDetails {
	var newest dto.BackupDetails
	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		backups := s.getRoutineBackups(e, routine, model.BackupTypeFull)
		if len(backups) == 0 {
			return false
		}
		newest = backups[len(backups)-1] // listings are sorted by creation time

		return newest.Created.After(after)
	})
	s.Require().True(ok, "routine %q listed no full backup created after %s within %s", routine, after, backupTimeout)

	return newest
}

// newestBackupCreated is when the newest listed backup of backupType was created,
// or the zero time when there is none.
func (s *Suite) newestBackupCreated(e *env, backupType model.BackupType) time.Time {
	backups := s.getBackups(e, backupType)
	if len(backups) == 0 {
		return time.Time{}
	}

	return backups[len(backups)-1].Created
}

// restore posts request to url and waits for the job it starts to succeed.
func (s *Suite) restore(e *env, url string, request any) dto.RestoreJobStatus {
	return s.restoreWithin(e, url, request, backupTimeout)
}

// restoreWithin is restore for a job that may take up to timeout.
func (s *Suite) restoreWithin(e *env, url string, request any, timeout time.Duration) dto.RestoreJobStatus {
	return s.waitForRestore(e, s.startRestore(e, url, request), timeout)
}

// startRestore posts request to the restore endpoint url and returns the id of the job it starts.
// A job still running when the test ends is canceled, so it does not run into the next test.
func (s *Suite) startRestore(e *env, url string, request any) int64 {
	requestBody, err := decoder.Marshal(request, decoder.JSON, false)
	s.Require().NoError(err)

	status, body := s.do(e, http.MethodPost, url, requestBody)
	s.Require().Equal(http.StatusAccepted, status, "start restore: %s", body)

	jobID, err := strconv.ParseInt(string(body), 10, 64)
	s.Require().NoError(err)

	t := s.T()
	t.Cleanup(func() { cancelRestore(t, e, jobID) })

	return jobID
}

// cancelRestore cancels the restore job and waits up to serverJobTimeout for it to end. Canceling a
// job that already ended does nothing. It runs after the test, whose context is already canceled.
func cancelRestore(t *testing.T, e *env, jobID int64) {
	t.Helper()

	ctx := context.WithoutCancel(t.Context())
	send := func(method, url string) []byte {
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			t.Errorf("restore job %d: %v", jobID, err)
			return nil
		}
		resp, err := e.client.Do(req)
		if err != nil {
			t.Errorf("restore job %d: %v", jobID, err)
			return nil
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		return body
	}

	send(http.MethodPost, fmt.Sprintf("%s/v1/restore/cancel/%d", e.baseURL, jobID))
	statusURL := fmt.Sprintf("%s/v1/restore/status/%d", e.baseURL, jobID)
	deadline := time.After(serverJobTimeout)
	for {
		var job dto.RestoreJobStatus
		if decoder.Deserialize(&job, bytes.NewReader(send(http.MethodGet, statusURL)), decoder.JSON) == nil &&
			job.Status != dto.RestoreRunning {
			return
		}

		select {
		case <-deadline:
			t.Errorf("restore job %d was still running %s after it was canceled", jobID, serverJobTimeout)
			return
		case <-time.After(pollInterval):
		}
	}
}

// waitForRestore polls the job for up to timeout until it stops running, and fails unless it succeeded.
func (s *Suite) waitForRestore(e *env, jobID int64, timeout time.Duration) dto.RestoreJobStatus {
	job := s.waitForRestoreEnd(e, jobID, timeout)
	s.Require().Equal(dto.RestoreSuccess, job.Status, "restore job failed with error: %s", job.Error)
	s.Equal(uint(100), job.CurrentRestore.PercentageDone, "a restore that succeeded is not 100%% done")

	return job
}

// waitForRestoreEnd polls the job for up to timeout until it stops running, whatever its outcome.
// While the job runs its progress must not fall, and stays capped at 99%.
func (s *Suite) waitForRestoreEnd(e *env, jobID int64, timeout time.Duration) dto.RestoreJobStatus {
	url := fmt.Sprintf("%s/v1/restore/status/%d", e.baseURL, jobID)

	var (
		job        dto.RestoreJobStatus
		percentage uint
	)

	ok := s.eventually(timeout, pollInterval, func() bool {
		status, body := s.do(e, http.MethodGet, url, nil)
		s.Require().Equal(http.StatusOK, status, "restore status: %s", body)
		s.Require().NoError(decoder.Deserialize(&job, bytes.NewReader(body), decoder.JSON))

		if job.Status != dto.RestoreRunning {
			return true
		}

		s.GreaterOrEqual(job.CurrentRestore.PercentageDone, percentage, "restore progress fell")
		s.LessOrEqual(job.CurrentRestore.PercentageDone, uint(99), "restore progress passed the cap")
		percentage = job.CurrentRestore.PercentageDone

		return false
	})
	s.Require().True(ok, "restore job %d was still running after %s", jobID, timeout)

	return job
}

// retrieveClusterConfiguration polls GET /v1/retrieve/configuration of the routine, for up to
// timeout, until it returns the configuration of the newest full backup, and returns the name and
// content of the one file it holds: the seed node's configuration.
func (s *Suite) retrieveClusterConfiguration(e *env, timeout time.Duration) (string, string) {
	retrieveURL := fmt.Sprintf("%s/v1/retrieve/configuration/%s/%d", e.baseURL, routineName, time.Now().UnixMilli())

	var body []byte
	ok := s.eventually(timeout, pollInterval, func() bool {
		var status int
		status, body = s.do(e, http.MethodGet, retrieveURL, nil)
		return status == http.StatusOK
	})
	s.Require().True(ok, "the cluster configuration is not retrieved: %s", body)

	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	s.Require().NoError(err)
	s.Require().Len(archive.File, 1, "one configuration file per node")
	file, err := archive.File[0].Open()
	s.Require().NoError(err)
	content, err := io.ReadAll(file)
	s.Require().NoError(err)
	s.Require().NoError(file.Close())

	return archive.File[0].Name, string(content)
}

// routineState reads the state of the routine baseConfig creates through
// GET /v1/backups/currentBackup.
func (s *Suite) routineState(e *env) dto.RoutineState {
	status, body := s.do(e, http.MethodGet, fmt.Sprintf("%s/v1/backups/currentBackup/%s", e.baseURL, routineName), nil)
	s.Require().Equal(http.StatusOK, status, "routine state: %s", body)

	var state dto.RoutineState
	s.Require().NoError(decoder.Deserialize(&state, bytes.NewReader(body), decoder.JSON))

	return state
}

// waitForNoBackupRunning polls until the routine state shows no backup running.
func (s *Suite) waitForNoBackupRunning(e *env) {
	var state dto.RoutineState
	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		state = s.routineState(e)
		return state.Full == nil && state.Incremental == nil
	})
	s.Require().True(ok, "a backup still runs: %+v", state)
}

// cancelBackup cancels the routine's running backups through POST /v1/backups/cancel.
func (s *Suite) cancelBackup(e *env) {
	status, body := s.do(e, http.MethodPost, fmt.Sprintf("%s/v1/backups/cancel/%s", e.baseURL, routineName), nil)
	s.Require().Equal(http.StatusAccepted, status, "cancel: %s", body)
}

// scheduleFullBackup asks ABS through POST /v1/backups/schedule to run one full backup of the
// routine after delay.
func (s *Suite) scheduleFullBackup(e *env, delay time.Duration) {
	url := fmt.Sprintf("%s/v1/backups/schedule/%s?delay=%d", e.baseURL, routineName, delay.Milliseconds())
	status, body := s.do(e, http.MethodPost, url, nil)
	s.Require().Equal(http.StatusAccepted, status, "schedule a full backup: %s", body)
}

// setRoutineEnabled enables or disables the routine through PUT /v1/config/routines/{name}/enable
// or /disable.
func (s *Suite) setRoutineEnabled(e *env, enabled bool) {
	action := "disable"
	if enabled {
		action = "enable"
	}

	url := fmt.Sprintf("%s/v1/config/routines/%s/%s", e.baseURL, routineName, action)
	status, body := s.do(e, http.MethodPut, url, nil)
	s.Require().Equal(http.StatusNoContent, status, "%s the routine: %s", action, body)
}

// addConfigEntity adds entity as name to section of the configuration, such as storage, policies or
// routines, through POST /v1/config/{section}/{name}.
func (s *Suite) addConfigEntity(e *env, section, name string, entity any) {
	body, err := decoder.Marshal(entity, decoder.JSON, false)
	s.Require().NoError(err)

	status, response := s.do(e, http.MethodPost, fmt.Sprintf("%s/v1/config/%s/%s", e.baseURL, section, name), body)
	s.Require().Equal(http.StatusCreated, status, "add %s %s: %s", section, name, response)
}

// applyConfig makes ABS reload its configuration file through POST /v1/config/apply.
func (s *Suite) applyConfig(e *env) {
	status, body := s.do(e, http.MethodPost, e.baseURL+"/v1/config/apply", nil)
	s.Require().Equal(http.StatusOK, status, "apply the configuration: %s", body)
}

// do sends one request to ABS and returns the status code and the whole body.
func (s *Suite) do(e *env, method, url string, body []byte) (int, []byte) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(s.T().Context(), method, url, reader)
	s.Require().NoError(err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := e.client.Do(req)
	s.Require().NoError(err)
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	s.Require().NoError(err)

	return resp.StatusCode, respBody
}
