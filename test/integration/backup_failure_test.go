//go:build integration

package integration

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestBackupFailure (B12) backs up from a cluster whose seed node does not answer, with a retry
// policy of two quick retries. The backup uses up its retries and fails: the retries and the
// failure are counted, no success is, nothing shows as running, no last full backup time is set
// and nothing is listed. A namespace the cluster lacks is not the missing dependency here: the
// info calls for it retry for about two minutes per attempt, whatever the routine's policy.
func (s *BackupSuite) TestBackupFailure() {
	const maxRetries = 2

	e := s.setupEnv(func(c *dto.Config) {
		c.AerospikeClusters[clusterName].SeedNodes = []dto.SeedNode{
			{HostName: s.seedNode.HostName, Port: dto.Port(s.freeHostPort())},
		}
		c.BackupPolicies[policyName].RetryPolicy = &dto.RetryPolicy{
			BaseTimeout: new(int64(100)),
			Multiplier:  new(1.0),
			MaxRetries:  new(maxRetries),
		}
	})
	retries := s.metricBackupEventCount(e, model.BackupTypeFull, outcomeRetry)
	s.triggerFullBackup(e)

	previousFailures := e.failuresBeforeTrigger[model.BackupTypeFull]
	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		return int(s.metricBackupEventCount(e, model.BackupTypeFull, outcomeFailure)) > previousFailures
	})
	s.Require().True(ok, "the backup did not fail")
	s.Equal(previousFailures+1, int(s.metricBackupEventCount(e, model.BackupTypeFull, outcomeFailure)))
	s.Equal(int(retries)+maxRetries, int(s.metricBackupEventCount(e, model.BackupTypeFull, outcomeRetry)),
		"retries of the failed backup")
	s.Equal(e.successesBeforeTrigger[model.BackupTypeFull], s.metricBackupSuccessEventCount(e, model.BackupTypeFull),
		"the failed backup counted a success")

	state := s.routineState(e)
	s.Nil(state.Full, "the failed backup still shows as running")
	s.Nil(state.LastFull, "the failed backup set the last full backup time")
	s.Empty(s.getBackups(e, model.BackupTypeFull), "a failed backup is listed")
}
