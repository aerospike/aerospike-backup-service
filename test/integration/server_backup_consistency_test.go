//go:build integration

package integration

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestServerFuzzyBackup runs a full backup with the policy's consistency set to fuzzy, so the
// server runs it with backup-policy fuzzy. A fuzzy backup restores only in fuzzy mode: ABS refuses
// a strict restore of it, and the refused restore leaves the destination namespace as it was.
func (s *ServerBackupSuite) TestServerFuzzyBackup() {
	const (
		fullAge  = 10
		strayKey = 7
		strayAge = 70
	)

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].Consistency = dto.BackupConsistencyFuzzy
	})

	s.seedRecordsIn(s.client, serverNamespace, []int{fullAge})
	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)

	fields := s.backupJobFields(jobIDOf(fullBackup.Key))
	s.Equal("fuzzy", fields["backup-policy"])
	s.Equal("fuzzy", fields["achieved_consistency"])
	s.Equal("fuzzy", fullBackup.Consistency, "the listing shows the achieved consistency")

	s.Run("fuzzy_by_path", func() {
		status := s.restoreByPathInto(e, fullBackup.Key, destinationClusterName,
			&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeFuzzy}})

		s.Equal(dto.RestoreSuccess, status.Status)
		s.assertRecordsIn(s.destinationClient, serverNamespace, []int{fullAge})
	})

	s.Run("strict_by_path", func() {
		s.putRecordIn(s.destinationClient, serverNamespace, strayKey, strayAge)
		before := s.restoreJobIDs()
		request := pathRestoreRequest(fullBackup.Key, destinationClusterName,
			&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict}})

		job := s.waitForRestoreEnd(e, s.startRestore(e, e.baseURL+"/v1/restore/full", request), serverJobTimeout)

		s.Equal(dto.RestoreFailure, job.Status)
		s.Contains(job.Error, `is fuzzy, and mode "strict" restores strict backups only`)
		s.Equal(before, s.restoreJobIDs(), "a restore job started")
		s.NotNil(s.recordBins(s.destinationClient, setName, strayKey), "the refused restore cleared the namespace")
	})
}
