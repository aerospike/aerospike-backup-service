//go:build integration

package integration

import (
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestScheduledBackups (B10) checks that the scheduler starts backups on its own. A routine
// scheduled every second backs up without a trigger; disabled through the config API it starts
// none, and enabled again it backs up again. A routine whose schedule does not fire runs one full
// backup through POST /v1/backups/schedule, no earlier than the delay asked for.
func (s *BackupSuite) TestScheduledBackups() {
	s.Run("cron", func() {
		e := s.setupEnv(func(c *dto.Config) {
			c.BackupRoutines[routineName].IntervalCron = everySecond
		})
		s.waitForRoutineBackupAfter(e, routineName, time.Time{})

		s.setRoutineEnabled(e, false)
		disabled := time.Now()
		s.waitForNoBackupRunning(e)
		// A backup the scheduler started before the disable was created before it.
		s.False(s.eventually(quietPeriod, pollInterval, func() bool {
			return s.newestBackupCreated(e, model.BackupTypeFull).After(disabled)
		}), "a disabled routine backed up")

		s.setRoutineEnabled(e, true)
		s.waitForRoutineBackupAfter(e, routineName, time.Now())

		// The tests after this one count the routine's backups.
		s.setRoutineEnabled(e, false)
		s.waitForNoBackupRunning(e)
	})

	s.Run("delay", func() {
		const delay = 2 * time.Second

		e := s.setupEnv() // baseConfig's routine runs yearly
		scheduled := time.Now()
		s.scheduleFullBackup(e, delay)

		backup := s.waitForRoutineBackupAfter(e, routineName, time.Time{})
		s.False(backup.Created.Before(scheduled.Add(delay).Truncate(time.Millisecond)),
			"the backup scheduled at %s with a delay of %s was created at %s", scheduled, delay, backup.Created)
		s.False(s.eventually(quietPeriod, pollInterval, func() bool {
			return len(s.getBackups(e, model.BackupTypeFull)) > 1
		}), "the scheduled backup ran more than once")
	})
}
