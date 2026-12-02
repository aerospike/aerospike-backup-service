//go:build integration

package integration

import (
	"fmt"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestServerRestoreFuzzyChainByTimestamp backs up a full and five incremental backups with the
// policy's consistency set to fuzzy, and restores the chain by timestamp in fuzzy mode, to the
// second incremental backup and to the last one. The server restores a fuzzy backup only in a job
// of its own, so ABS runs one job per backup, oldest first: the record every backup updates ends
// with its value from the newest backup restored. Such a job applies no deletes, so the record
// deleted before the second incremental backup is restored from the full one.
func (s *ServerBackupSuite) TestServerRestoreFuzzyChainByTimestamp() {
	const (
		incrementals = 5
		updatedKey   = 0
		deletedKey   = 1
		updatedAge   = 10
		deletedAge   = 1
		newAge       = 20
	)

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].Consistency = dto.BackupConsistencyFuzzy
	})

	s.seedRecordsIn(s.client, serverNamespace, []int{updatedAge, deletedAge})
	chain := []dto.BackupDetails{s.backUp(e, model.BackupTypeFull)}

	for i := 1; i <= incrementals; i++ {
		s.putRecordIn(s.client, serverNamespace, updatedKey, updatedAge+i)
		s.putRecordIn(s.client, serverNamespace, deletedKey+i, newAge+i)
		if i == 2 {
			s.deleteDurably(s.client, deletedKey)
		}

		backup := s.backUp(e, model.BackupTypeIncremental)
		s.Require().True(backup.Created.After(chain[i-1].Created), "a restore to a backup's time takes the next one too")
		chain = append(chain, backup)
	}

	for _, last := range []int{2, incrementals} {
		s.Run(fmt.Sprintf("to_incremental_%d", last), func() {
			s.emptyNamespace(s.destinationClient, serverNamespace)
			before := s.restoreJobIDs()

			status := s.restoreByTimestampInto(e, chain[last].Created, destinationClusterName, dto.RestoreModeFuzzy)

			s.Equal(dto.RestoreSuccess, status.Status)
			s.Len(s.restoreJobIDs(), len(before)+last+1, "one server job for each backup")

			want := map[int]int{updatedKey: updatedAge + last, deletedKey: deletedAge}
			for i := 1; i <= last; i++ {
				want[deletedKey+i] = newAge + i
			}
			s.Equal(want, s.recordAges(s.destinationClient, incrementals+2))
		})
	}
}

// TestServerRestoreMixedChainByTimestamp backs up a strict full backup, a strict incremental
// backup, a fuzzy one and another strict one, changing the policy's consistency between them, and
// restores the chain by timestamp in fuzzy mode, to the fuzzy backup and to the last one. ABS
// restores the two strict backups before the fuzzy one in one server job, and each later backup
// in a job of its own. Only the job of more than one backup applies deletes: the record deleted
// before the first incremental backup is gone, and the one deleted before the last backup stays.
func (s *ServerBackupSuite) TestServerRestoreMixedChainByTimestamp() {
	const keys = 6

	e := s.setupEnv(s.serverBackupConfig)

	// Key 0 is updated before every backup. Key 1 is deleted before the first incremental backup
	// and key 2 before the last one. Keys 3 to 5 are each new in one incremental backup.
	s.seedRecordsIn(s.client, serverNamespace, []int{10, 1, 2})
	full := s.backUp(e, model.BackupTypeFull)

	s.putRecordIn(s.client, serverNamespace, 0, 11)
	s.putRecordIn(s.client, serverNamespace, 3, 21)
	s.deleteDurably(s.client, 1)
	strict := s.backUp(e, model.BackupTypeIncremental)

	s.setBackupConsistency(e, dto.BackupConsistencyFuzzy)
	s.putRecordIn(s.client, serverNamespace, 0, 12)
	s.putRecordIn(s.client, serverNamespace, 4, 22)
	fuzzy := s.backUp(e, model.BackupTypeIncremental)

	s.setBackupConsistency(e, dto.BackupConsistencyStrict)
	s.putRecordIn(s.client, serverNamespace, 0, 13)
	s.putRecordIn(s.client, serverNamespace, 5, 23)
	s.deleteDurably(s.client, 2)
	last := s.backUp(e, model.BackupTypeIncremental)

	s.Require().Equal([]string{"strict", "strict", "fuzzy", "strict"},
		[]string{full.Consistency, strict.Consistency, fuzzy.Consistency, last.Consistency})

	tests := []struct {
		name     string
		to       dto.BackupDetails
		wantJobs int
		want     map[int]int
	}{
		{name: "to_the_fuzzy_backup", to: fuzzy, wantJobs: 2, want: map[int]int{0: 12, 2: 2, 3: 21, 4: 22}},
		{name: "to_the_last_backup", to: last, wantJobs: 3, want: map[int]int{0: 13, 2: 2, 3: 21, 4: 22, 5: 23}},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.emptyNamespace(s.destinationClient, serverNamespace)
			before := s.restoreJobIDs()

			status := s.restoreByTimestampInto(e, tt.to.Created, destinationClusterName, dto.RestoreModeFuzzy)

			s.Equal(dto.RestoreSuccess, status.Status)
			s.Len(s.restoreJobIDs(), len(before)+tt.wantJobs)
			s.Equal(tt.want, s.recordAges(s.destinationClient, keys))
		})
	}
}
