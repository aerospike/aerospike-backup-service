//go:build integration

package integration

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestBackupProgressAndCancel (B11) slows a full backup down with the policy's records-per-second,
// reads its progress through GET /v1/backups/currentBackup while it runs, and cancels it through
// POST /v1/backups/cancel. The cancel is counted as canceled, not as a success or a failure; after
// it nothing runs, no last full backup time is set and no backup is listed.
func (s *BackupSuite) TestBackupProgressAndCancel() {
	const records = 100

	ages := make([]int, records)
	for i := range ages {
		ages[i] = i + 1
	}
	s.seedRecords(ages)

	// The base policy's one scan at 10 records per second takes about 10 s.
	e := s.setupEnv(func(c *dto.Config) {
		c.BackupPolicies[policyName].RecordsPerSecond = new(10)
	})
	canceled := s.metricBackupEventCount(e, model.BackupTypeFull, outcomeCanceled)
	s.triggerFullBackup(e)

	var first, running *dto.RunningJob
	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		running = s.routineState(e).Full
		if running == nil || running.DoneRecords == 0 {
			return false
		}
		if first == nil {
			first = running
		}

		return running.DoneRecords > first.DoneRecords
	})
	s.Require().True(ok, "the running full backup reported no progress: first %+v, last %+v", first, running)
	s.Equal(uint64(records), running.TotalRecords)
	s.Less(running.DoneRecords, uint64(records), "the backup ended before the cancel")
	s.GreaterOrEqual(running.PercentageDone, first.PercentageDone, "progress fell")
	s.LessOrEqual(running.PercentageDone, uint(99), "progress passed the cap")

	s.cancelBackup(e)

	ok = s.eventually(backupTimeout, pollInterval, func() bool {
		return s.metricBackupEventCount(e, model.BackupTypeFull, outcomeCanceled) > canceled
	})
	s.Require().True(ok, "the cancel was not counted")
	s.Equal(int(canceled)+1, int(s.metricBackupEventCount(e, model.BackupTypeFull, outcomeCanceled)))
	s.Equal(e.successesBeforeTrigger[model.BackupTypeFull], s.metricBackupSuccessEventCount(e, model.BackupTypeFull),
		"the canceled backup counted a success")
	s.Equal(e.failuresBeforeTrigger[model.BackupTypeFull],
		int(s.metricBackupEventCount(e, model.BackupTypeFull, outcomeFailure)), "the canceled backup counted a failure")

	state := s.routineState(e)
	s.Nil(state.Full, "the canceled backup still shows as running")
	s.Nil(state.LastFull, "the canceled backup set the last full backup time")
	s.Empty(s.getBackups(e, model.BackupTypeFull), "a canceled backup is listed")
}
