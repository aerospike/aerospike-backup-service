//go:build integration

package integration

import (
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestServerFuzzyBackup runs a full and an incremental backup with the policy's consistency set
// to fuzzy, so the server runs them with backup-policy fuzzy. A fuzzy backup restores only in
// fuzzy mode and only on its own. ABS refuses a strict restore of it and a fuzzy restore of the
// chain, and a refused restore leaves the destination namespace as it was.
func (s *ServerBackupSuite) TestServerFuzzyBackup() {
	const (
		fullAge        = 10
		incrementalAge = 11
		strayKey       = 7
		strayAge       = 70
	)

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].Consistency = dto.BackupConsistencyFuzzy
	})

	s.seedRecordsIn(s.client, serverNamespace, []int{fullAge})
	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.waitForLastBackup(e, model.BackupTypeFull, fullBackup.Created)

	fields := s.backupJobFields(jobIDOf(fullBackup.Key))
	s.Equal("fuzzy", fields["backup-policy"])
	s.Equal("fuzzy", fields["achieved_consistency"])
	s.Equal("fuzzy", fullBackup.Consistency, "the listing shows the achieved consistency")

	s.seedRecordsIn(s.client, serverNamespace, []int{incrementalAge})
	s.triggerIncrementalBackup(e)
	s.waitForFinishedBackup(e, model.BackupTypeIncremental)

	s.Run("fuzzy_by_path", func() {
		status := s.restoreByPathInto(e, fullBackup.Key, destinationClusterName,
			&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeFuzzy}})

		s.Equal(dto.RestoreSuccess, status.Status)
		s.assertRecordsIn(s.destinationClient, serverNamespace, []int{fullAge})
	})

	tests := []struct {
		name    string
		url     string
		request any
		wantErr string
	}{
		{
			name: "strict_by_path",
			url:  "/v1/restore/full",
			request: pathRestoreRequest(fullBackup.Key, destinationClusterName,
				&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict}}),
			wantErr: `is fuzzy, and mode "strict" restores strict backups only`,
		},
		{
			name:    "fuzzy_by_timestamp",
			url:     "/v1/restore/timestamp",
			request: timestampRestoreRequest(time.Now(), destinationClusterName, dto.RestoreModeFuzzy),
			wantErr: "the server restores more than one backup only when every one is strict",
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.putRecordIn(s.destinationClient, serverNamespace, strayKey, strayAge)
			before := s.restoreJobIDs()

			job := s.waitForRestoreEnd(e, s.startRestore(e, e.baseURL+tt.url, tt.request), serverJobTimeout)

			s.Equal(dto.RestoreFailure, job.Status)
			s.Contains(job.Error, tt.wantErr)
			s.Equal(before, s.restoreJobIDs(), "a restore job started")
			s.NotNil(s.recordBins(s.destinationClient, setName, strayKey), "the refused restore cleared the namespace")
		})
	}
}
