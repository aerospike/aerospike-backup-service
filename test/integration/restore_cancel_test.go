//go:build integration

package integration

import (
	"bytes"
	"fmt"
	"net/http"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
)

// TestRestoreCancel (B14) slows a restore down with the policy's tps, reads it as running through
// GET /v1/restore/status, and cancels it through POST /v1/restore/cancel. The job ends CANCELED,
// the cancel is counted, and the namespace holds fewer records than the backup.
func (s *BackupSuite) TestRestoreCancel() {
	const records = 100

	ages := make([]int, records)
	for i := range ages {
		ages[i] = i + 1
	}
	s.seedRecords(ages)

	e := s.setupEnv()
	s.triggerFullBackup(e)
	backup := s.waitForFullBackup(e)
	s.truncateNamespace()
	canceled := s.metricRestoreEventCount(e, outcomeCanceled)

	// 10 records per second restore the backup in about 10 s.
	request := defaultRestoreRequest(backup.Key)
	request.Policy.Tps = new(10)
	jobID := s.startRestore(e, e.baseURL+"/v1/restore/full", request)

	statusURL := fmt.Sprintf("%s/v1/restore/status/%d", e.baseURL, jobID)
	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		status, body := s.do(e, http.MethodGet, statusURL, nil)
		s.Require().Equal(http.StatusOK, status, "restore status: %s", body)

		var job dto.RestoreJobStatus
		s.Require().NoError(decoder.Deserialize(&job, bytes.NewReader(body), decoder.JSON))
		s.Require().Equal(dto.RestoreRunning, job.Status, "the restore ended before the cancel: %s", job.Error)

		return job.ReadRecords > 0
	})
	s.Require().True(ok, "the running restore read no records")

	status, body := s.do(e, http.MethodPost, fmt.Sprintf("%s/v1/restore/cancel/%d", e.baseURL, jobID), nil)
	s.Require().Equal(http.StatusAccepted, status, "cancel: %s", body)

	job := s.waitForRestoreEnd(e, jobID, backupTimeout)
	s.Equal(dto.RestoreCanceled, job.Status)
	s.Less(s.recordCount(namespace), records, "the canceled restore wrote every record")

	ok = s.eventually(backupTimeout, pollInterval, func() bool {
		return s.metricRestoreEventCount(e, outcomeCanceled) > canceled
	})
	s.Require().True(ok, "the cancel was not counted")
	s.Equal(canceled+1, s.metricRestoreEventCount(e, outcomeCanceled))
}
