//go:build integration

package integration

import (
	"net/http"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	listermodels "github.com/aerospike/backup-go/pkg/server/lister/models"
)

// TestServerFuzzyRestoreIntoSource backs up the source cluster and restores the backup in fuzzy
// mode into the source cluster itself, which stays live. A record is written only when its live
// generation is lower than the backup copy's: a record updated after the backup keeps its live
// value, while a deleted record and one deleted and written again get their backed-up values
// back. A record the backup does not hold stays. The restore sets a retry policy, which the server
// accepts for a fuzzy restore, and its status counts the records of the backup and, as fresher,
// those the generation check kept out.
func (s *ServerBackupSuite) TestServerFuzzyRestoreIntoSource() {
	e := s.setupEnv(s.serverBackupConfig)
	s.seedRecordsIn(s.client, serverNamespace, []int{10, 20, 30})
	s.putRecordIn(s.client, serverNamespace, 2, 30) // backed up at generation 2

	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)

	s.putRecordIn(s.client, serverNamespace, 0, 99) // generation 2, above the backup copy's
	s.deleteRecordIn(s.client, serverNamespace, 1)
	s.deleteRecordIn(s.client, serverNamespace, 2)
	s.putRecordIn(s.client, serverNamespace, 2, 77) // generation 1, below the backup copy's
	s.putRecordIn(s.client, serverNamespace, 3, 40)

	status := s.restoreByPathInto(e, fullBackup.Key, clusterName,
		&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{
			Mode:        dto.RestoreModeFuzzy,
			RetryPolicy: &dto.RetryPolicy{BaseTimeout: new(int64(200)), Multiplier: new(1.5), MaxRetries: new(2)},
		}})

	s.Equal(dto.RestoreSuccess, status.Status)
	// The server counts a record once per lane it reads it from (SERVER-1972): three or more.
	s.GreaterOrEqual(status.ReadRecords, uint64(3))
	// Record 0 is kept out at least once; the count also holds copies of a record already written.
	s.GreaterOrEqual(status.FresherRecords, uint64(1))
	s.assertRecordsIn(s.client, serverNamespace, []int{99, 20, 30, 40})
}

// TestServerFuzzyRestoreByTimestamp backs up a full and an incremental backup of the source
// cluster, deletes the record, and restores the chain by timestamp in fuzzy mode into the source
// cluster. The backups apply oldest first, so the record ends with its value from the incremental
// backup.
func (s *ServerBackupSuite) TestServerFuzzyRestoreByTimestamp() {
	const (
		fullAge        = 10
		incrementalAge = 11
	)

	e := s.setupEnv(s.serverBackupConfig)

	s.seedRecordsIn(s.client, serverNamespace, []int{fullAge})
	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.waitForLastBackup(e, model.BackupTypeFull, fullBackup.Created)

	s.seedRecordsIn(s.client, serverNamespace, []int{incrementalAge})
	s.triggerIncrementalBackup(e)
	s.waitForFinishedBackup(e, model.BackupTypeIncremental)

	s.deleteRecordIn(s.client, serverNamespace, 0)

	status := s.restoreByTimestampInto(e, time.Now(), clusterName, dto.RestoreModeFuzzy)

	s.Equal(dto.RestoreSuccess, status.Status)
	s.assertRecordsIn(s.client, serverNamespace, []int{incrementalAge})
}

// TestServerRestoreRequestRejected sends restore requests that server mode does not accept: one
// by path and one by timestamp without a mode, which server mode requires, one with a mode that
// does not exist, one with an option the server has no equivalent for, and one with a namespace
// mapping. Each is rejected before any job starts.
func (s *ServerBackupSuite) TestServerRestoreRequestRejected() {
	e := s.setupEnv(s.serverBackupConfig)

	byPath := func(policy dto.BaseRestorePolicy) dto.RestoreRequest {
		return pathRestoreRequest("261101T120000-aaaa", destinationClusterName,
			&dto.RestorePolicy{BaseRestorePolicy: policy})
	}

	tests := []struct {
		name    string
		path    string
		request any
		wantErr string
	}{
		{
			name:    "by path without a mode",
			path:    "/v1/restore/full",
			request: byPath(dto.BaseRestorePolicy{}),
			wantErr: `"mode" required`,
		},
		{
			name:    "by timestamp without a mode",
			path:    "/v1/restore/timestamp",
			request: timestampRestoreRequest(time.Now(), destinationClusterName, ""),
			wantErr: `"mode" required`,
		},
		{
			name:    "unknown mode",
			path:    "/v1/restore/full",
			request: byPath(dto.BaseRestorePolicy{Mode: "cold"}),
			wantErr: "'cold' is not a valid mode",
		},
		{
			name:    "option the server lacks",
			path:    "/v1/restore/full",
			request: byPath(dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict, Replace: new(true)}),
			wantErr: `restore policy sets replace, which backup-mode "server" does not support`,
		},
		{
			name: "namespace mapping",
			path: "/v1/restore/full",
			request: byPath(dto.BaseRestorePolicy{
				Mode:      dto.RestoreModeStrict,
				Namespace: &dto.RestoreNamespace{Source: serverNamespace, Destination: otherNamespace},
			}),
			wantErr: `restore policy sets namespace, which backup-mode "server" does not support`,
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			body, err := decoder.Marshal(tt.request, decoder.JSON, false)
			s.Require().NoError(err)
			before := s.restoreJobIDs()

			status, response := s.do(e, http.MethodPost, e.baseURL+tt.path, body)

			s.Equal(http.StatusBadRequest, status)
			s.Contains(string(response), tt.wantErr)
			s.Equal(before, s.restoreJobIDs(), "a restore job started")
		})
	}
}

// TestServerStrictRestoreOfFuzzyBackupRejected seeds a fuzzy backup and restores it in strict
// mode, by path and by timestamp. ABS refuses each restore before the server is asked, so the
// destination namespace keeps its records. The backup is seeded, since the refusal reads only its
// metadata.
func (s *ServerBackupSuite) TestServerStrictRestoreOfFuzzyBackupRejected() {
	const strayKey = 7

	key := s.seedServerBackup(s.storagePath(), listermodels.Metadata{
		BackupID: "250101T000000-fuz1", Namespace: serverNamespace, Status: listermodels.BackupStatusComplete,
		AchievedConsistency: listermodels.AchievedConsistencyFuzzy,
	})
	e := s.setupEnv(s.serverBackupConfig)

	tests := []struct {
		name    string
		url     string
		request any
	}{
		{
			name: "by path",
			url:  "/v1/restore/full",
			request: pathRestoreRequest(key, destinationClusterName,
				&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict}}),
		},
		{
			name:    "by timestamp",
			url:     "/v1/restore/timestamp",
			request: timestampRestoreRequest(time.Now(), destinationClusterName, dto.RestoreModeStrict),
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.putRecordIn(s.destinationClient, serverNamespace, strayKey, 70)
			before := s.restoreJobIDs()

			job := s.waitForRestoreEnd(e, s.startRestore(e, e.baseURL+tt.url, tt.request), serverJobTimeout)

			s.Equal(dto.RestoreFailure, job.Status)
			s.Contains(job.Error, `backup `+key+` is fuzzy, and mode "strict" restores strict backups only`)
			s.Equal(before, s.restoreJobIDs(), "a restore job started")
			s.NotNil(s.recordBins(s.destinationClient, setName, strayKey), "the refused restore cleared the namespace")
		})
	}
}

// TestServerStrictRestoreOfIncrementalBackupRejected seeds an incremental backup and restores it
// by path in strict mode. The server would clear the namespace and load only the backup's changes,
// so ABS refuses the restore before the server is asked, and the destination namespace keeps its
// records. The backup is seeded, since the refusal reads only its metadata.
func (s *ServerBackupSuite) TestServerStrictRestoreOfIncrementalBackupRejected() {
	const strayKey = 7

	key := s.seedServerBackup(s.storagePath(), listermodels.Metadata{
		BackupID: "250101T001000-inc1", Namespace: serverNamespace, Status: listermodels.BackupStatusComplete,
		AchievedConsistency: listermodels.AchievedConsistencyStrict,
		BackupType:          listermodels.BackupTypeIncremental,
		ModifiedAfterUnixS:  time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix(),
	})
	e := s.setupEnv(s.serverBackupConfig)
	s.putRecordIn(s.destinationClient, serverNamespace, strayKey, 70)
	before := s.restoreJobIDs()
	request := pathRestoreRequest(key, destinationClusterName,
		&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict}})

	job := s.waitForRestoreEnd(e, s.startRestore(e, e.baseURL+"/v1/restore/incremental", request), serverJobTimeout)

	s.Equal(dto.RestoreFailure, job.Status)
	s.Contains(job.Error, `backup `+key+` is incremental, and mode "strict" would clear the namespace`)
	s.Equal(before, s.restoreJobIDs(), "a restore job started")
	s.NotNil(s.recordBins(s.destinationClient, setName, strayKey), "the refused restore cleared the namespace")
}
