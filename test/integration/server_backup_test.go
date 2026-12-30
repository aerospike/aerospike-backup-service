//go:build integration

package integration

import (
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	as "github.com/aerospike/aerospike-client-go/v8"
)

// TestServerRestoreByPath mirrors TestRestoreByPath with server-side backup: runs a full
// backup, restores it via POST /v1/restore/full, and verifies the backup details, the restored
// data and the exposed restore metrics. After the backup a record changes and another is added:
// a strict restore leaves exactly the backed-up data.
func (s *ServerBackupSuite) TestServerRestoreByPath() {
	e := s.setupEnv(s.serverBackupConfig)
	s.seedRecordsIn(s.client, serverNamespace, []int{10, 20, 30})
	successCount := s.metricRestoreSuccessEventCount(e)

	triggered := time.Now()
	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.assertServerBackupDetails(fullBackup, triggered)
	s.Run("record_count", func() {
		s.Equal(uint64(3), fullBackup.RecordCount)
	})

	s.putRecordIn(s.client, serverNamespace, 0, 99)
	s.putRecordIn(s.client, serverNamespace, 7, 70)

	status := s.restoreStrict(e, fullBackup.Key)
	s.Equal(dto.RestoreSuccess, status.Status)
	s.Run("inserted_records", func() {
		s.Equal(uint64(3), status.InsertedRecords)
	})
	s.Empty(status.Error)
	s.assertRecordsIn(s.client, serverNamespace, []int{10, 20, 30})
	s.Nil(s.recordBins(setName, 7), "a record the backup does not hold was kept")
	s.assertMetricRestoreSuccessEventCount(e, successCount+1)
}

// TestServerBackupRestoreWithIndexes mirrors TestBackupRestoreWithIndexes with server-side
// backup: backs up a secondary index and a set index, drops them, and checks that restoring the
// backup creates them again.
func (s *ServerBackupSuite) TestServerBackupRestoreWithIndexes() {
	const wantIndexes = 2 // age_sidx + set_sidx

	e := s.setupEnv(s.serverBackupConfig, fuzzyBackups)

	task, err := s.client.CreateIndex(nil, serverNamespace, setName, "age_sidx", ageBin, as.NUMERIC)
	s.Require().NoError(err)
	s.Require().NoError(<-task.OnComplete())

	setTask, err := s.client.CreateSetIndex(nil, serverNamespace, setName, "set_sidx")
	s.Require().NoError(err)
	s.Require().NoError(<-setTask.OnComplete())

	s.T().Cleanup(func() {
		// Either is missing when the test failed before restoring.
		_ = s.client.DropIndex(nil, serverNamespace, setName, "age_sidx")
		_ = s.client.DropIndex(nil, serverNamespace, setName, "set_sidx")
	})

	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.Run("backup_index_count", func() {
		s.Equal(uint64(wantIndexes), fullBackup.SecondaryIndexCount)
	})

	s.Require().NoError(s.client.DropIndex(nil, serverNamespace, setName, "age_sidx"))
	s.Require().NoError(s.client.DropIndex(nil, serverNamespace, setName, "set_sidx"))

	restoreStatus := s.restoreFuzzyIntoEmpty(e, fullBackup.Key)
	s.Run("restore_index_count", func() {
		s.T().Skip("SERVER-2448: a server restore reports no index count")
		s.Equal(uint64(wantIndexes), restoreStatus.IndexCount)
	})

	indexes := s.indexes()
	s.Contains(indexes, "age_sidx", "secondary index not backed up or not restored")
	s.Contains(indexes, "set_sidx", "set index not backed up or not restored")
}

// TestScanBackupStoresClusterConfiguration runs a full backup in scan mode with
// with-cluster-configuration. ABS then generates the node's configuration file itself, which it
// can only do for the server versions modules/schema has a schema of. The test is in this suite
// because its node is a released version, while the stock nodes may run a version still in
// development, which has no schema yet.
func (s *ServerBackupSuite) TestScanBackupStoresClusterConfiguration() {
	e := s.setupEnv(func(c *dto.Config) {
		c.BackupRoutines[routineName].Namespaces = new([]dto.NamespaceName{serverNamespace})
		c.BackupPolicies[policyName].WithClusterConfig = new(true)
	})
	s.seedRecordsIn(s.client, serverNamespace, []int{10})

	s.triggerFullBackup(e)
	s.waitForFullBackup(e)

	configuration := s.retrieveClusterConfiguration(e)
	s.Contains(configuration, "namespace "+serverNamespace+" {")
	s.Contains(configuration, "namespace "+otherNamespace+" {")
	// Neither namespace has strong consistency, so the node reports mrt-duration 0 for both, and
	// would not start with a file that contains it.
	s.NotContains(configuration, "mrt-duration")
}

// TestServerRestoreByTimestampWorkflow mirrors TestRestoreByTimestampWorkflow with server-side
// backup: runs full backup, incremental backup, empty incremental backup, then restores the
// namespace to a point in time via POST /v1/restore/timestamp.
// A point in time between the two backups restores the empty full backup alone, and one before
// the full backup restores nothing. The policy sets with-cluster-configuration, so only the full
// backup holds the node's configuration file. Subtests share env, backup storage, and Aerospike
// state.
func (s *ServerBackupSuite) TestServerRestoreByTimestampWorkflow() {
	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].WithClusterConfig = new(true)
	})
	// Subtests have their own names, which storagePath derives the path from.
	storagePath := s.storagePath()

	var fullBackup, incrBackup dto.BackupDetails

	s.Run("full", func() {
		successCount := s.metricBackupSuccessEventCount(e, model.BackupTypeFull)
		s.triggerFullBackup(e)
		fullBackup = s.waitForFinishedBackup(e, model.BackupTypeFull)
		s.assertServerBackupListed(e, model.BackupTypeFull, fullBackup)
		s.assertMetricBackupSuccessEventCount(e, model.BackupTypeFull, successCount+1)
		s.assertMetricLastSuccessfulBackup(e, model.BackupTypeFull, fullBackup.Created)
		s.waitForLastBackup(e, model.BackupTypeFull, fullBackup.Created)
		s.Run("cluster_configuration", func() {
			s.assertClusterConfiguration(e)
		})
	})

	s.Run("incremental", func() {
		s.seedRecordsIn(s.client, serverNamespace, []int{1})
		// The next incremental starts at this one's start, in whole seconds: a record written in
		// that second would be in both, and the next one would not be empty.
		time.Sleep(time.Second)
		s.triggerIncrementalBackup(e)
		incrBackup = s.waitForFinishedBackup(e, model.BackupTypeIncremental)
		s.Run("record_count", func() {
			s.Equal(uint64(1), incrBackup.RecordCount)
		})
		s.Run("no_cluster_configuration", func() {
			s.assertNoClusterConfiguration(storagePath, incrBackup.Key)
		})
		s.assertServerBackupListed(e, model.BackupTypeIncremental, incrBackup)
		s.GreaterOrEqual(incrBackup.Created.Unix(), fullBackup.Created.Unix())
		s.assertMetricLastSuccessfulBackup(e, model.BackupTypeIncremental, incrBackup.Created)
		s.waitForLastBackup(e, model.BackupTypeIncremental, incrBackup.Created)
	})

	s.Run("empty_incremental", func() {
		successCount := s.metricBackupSuccessEventCount(e, model.BackupTypeIncremental)
		s.triggerIncrementalBackup(e)
		emptyBackup := s.waitForFinishedBackup(e, model.BackupTypeIncremental)
		s.assertMetricBackupSuccessEventCount(e, model.BackupTypeIncremental, successCount+1)
		s.Run("listed", func() {
			s.assertIncrementalBackupCount(e, 2)
			s.Zero(emptyBackup.RecordCount)
			s.assertMetricLastSuccessfulBackup(e, model.BackupTypeIncremental, emptyBackup.Created)
		})
	})

	// The chain ends with the empty incremental backup.
	s.Run("restore_by_timestamp", func() {
		successCount := s.metricRestoreSuccessEventCount(e)
		status := s.restoreStrictToTime(e, time.Now())
		s.Equal(dto.RestoreSuccess, status.Status)
		s.Run("inserted_records", func() {
			s.Equal(uint64(1), status.InsertedRecords)
		})
		s.Empty(status.Error)
		s.assertRecordsIn(s.client, serverNamespace, []int{1})
		s.assertMetricRestoreSuccessEventCount(e, successCount+1)
	})

	s.Run("restore_between_full_and_incremental", func() {
		between := fullBackup.Created.Add(incrBackup.Created.Sub(fullBackup.Created) / 2)
		s.Require().True(between.After(fullBackup.Created) && between.Before(incrBackup.Created))

		status := s.restoreStrictToTime(e, between)
		s.Empty(status.Error)
		s.Nil(s.recordBins(setName, 0), "the strict restore kept a record the backup does not hold")
	})

	s.Run("restore_before_full", func() {
		request := timestampRestoreRequest(fullBackup.Created.Add(-time.Second), dto.RestoreModeStrict)
		job := s.waitForRestoreEnd(e, s.startRestore(e, e.baseURL+"/v1/restore/timestamp", request),
			serverJobTimeout)

		s.Equal(dto.RestoreFailure, job.Status)
		s.Contains(job.Error, "no full backups found")
		// The failed restore left the namespace as the last restore did.
		s.Nil(s.recordBins(setName, 0), "the failed restore wrote a record")
	})
}

// TestServerRestoreByTimestampIntoEmptyNamespace restores a full and an incremental backup by
// timestamp into a namespace that holds no records, in each restore mode, then in fuzzy mode into
// the live namespace, then with a filter-exp in each mode. An empty namespace is where restore by
// timestamp switches a scan restore to the unique policy, which applies a chain newest first; the
// server takes a chain only full backup first.
func (s *ServerBackupSuite) TestServerRestoreByTimestampIntoEmptyNamespace() {
	e := s.setupEnv(s.serverBackupConfig)

	s.seedRecordsIn(s.client, serverNamespace, []int{1})
	s.triggerFullBackup(e)
	fullBackup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.waitForLastBackup(e, model.BackupTypeFull, fullBackup.Created)

	// Key 0 changes and key 1 is new: the incremental holds both, and must be applied last.
	s.seedRecordsIn(s.client, serverNamespace, []int{2, 3})
	s.triggerIncrementalBackup(e)
	incrBackup := s.waitForFinishedBackup(e, model.BackupTypeIncremental)
	s.waitForLastBackup(e, model.BackupTypeIncremental, incrBackup.Created)

	for _, mode := range []dto.RestoreMode{dto.RestoreModeStrict, dto.RestoreModeFuzzy} {
		s.Run(string(mode), func() {
			s.emptyNamespace(serverNamespace)

			status := s.restoreToTime(e, time.Now(), mode)

			s.Empty(status.Error)
			s.assertRecordsIn(s.client, serverNamespace, []int{2, 3})
		})
	}

	// A record deleted in the live namespace comes back with its value from the incremental backup.
	s.Run("fuzzy_into_live", func() {
		s.deleteRecordIn(s.client, serverNamespace, 0)

		status := s.restoreToTime(e, time.Now(), dto.RestoreModeFuzzy)

		s.Equal(dto.RestoreSuccess, status.Status)
		s.assertRecordsIn(s.client, serverNamespace, []int{2, 3})
	})

	// age < 2 matches key 0 only in the full backup and key 1 in no backup, so key 0 comes back
	// with its older value and key 1 not at all.
	ageFilter, err := as.ExpLess(as.ExpIntBin(ageBin), as.ExpIntVal(2)).Base64()
	s.Require().NoError(err)
	for _, mode := range []dto.RestoreMode{dto.RestoreModeStrict, dto.RestoreModeFuzzy} {
		s.Run("filter_exp_"+string(mode), func() {
			s.emptyNamespace(serverNamespace)
			request := timestampRestoreRequest(time.Now(), mode)
			request.Policy.FilterExpression = ageFilter

			status := s.restoreWithin(e, e.baseURL+"/v1/restore/timestamp", request, serverJobTimeout)

			s.Empty(status.Error)
			s.assertRecordsIn(s.client, serverNamespace, []int{1})
			s.Nil(s.recordBins(setName, 1), "a record no backup version of which matches was restored")
		})
	}
}

// TestServerRestoreByTimestampCumulativeWorkflow mirrors TestRestoreByTimestampCumulativeWorkflow
// with fuzzy server-side backups: runs full backup, incremental backup, another incremental
// backup, then restores the emptied namespace to a point in time, in fuzzy mode. Since the mode
// is cumulative, the second incremental covers the first one, which the restore skips.
func (s *ServerBackupSuite) TestServerRestoreByTimestampCumulativeWorkflow() {
	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].IncrMode = dto.IncrModeCumulative
	}, fuzzyBackups)

	var fullBackup, incrBackup1, incrBackup2 dto.BackupDetails

	s.Run("full", func() {
		s.triggerFullBackup(e)
		fullBackup = s.waitForFinishedBackup(e, model.BackupTypeFull)
		s.assertServerBackupListed(e, model.BackupTypeFull, fullBackup)
		s.waitForLastBackup(e, model.BackupTypeFull, fullBackup.Created)
	})

	s.Run("incremental_1", func() {
		s.seedRecordsIn(s.client, serverNamespace, []int{1})
		s.triggerIncrementalBackup(e)
		incrBackup1 = s.waitForFinishedBackup(e, model.BackupTypeIncremental)
		s.Run("record_count", func() {
			s.Equal(uint64(1), incrBackup1.RecordCount)
		})
		s.assertServerBackupListed(e, model.BackupTypeIncremental, incrBackup1)
		s.Greater(incrBackup1.Created.Unix(), fullBackup.Created.Unix())
		s.waitForLastBackup(e, model.BackupTypeIncremental, incrBackup1.Created)
	})

	s.Run("incremental_2", func() {
		s.seedRecordsIn(s.client, serverNamespace, []int{1, 2})
		s.triggerIncrementalBackup(e)
		// Both records changed after the first incremental, so the second holds 2 in either mode;
		// its From time shows that it is cumulative.
		incrBackup2 = s.waitForFinishedBackup(e, model.BackupTypeIncremental)
		s.Run("record_count", func() {
			s.Equal(uint64(2), incrBackup2.RecordCount)
		})
		s.assertServerBackupListed(e, model.BackupTypeIncremental, incrBackup2)
		s.Greater(incrBackup2.Created.Unix(), incrBackup1.Created.Unix())
		s.True(incrBackup2.From.Equal(fullBackup.Created), "cumulative incremental from %s, want %s",
			incrBackup2.From, fullBackup.Created)
	})

	// The chain starts with the full backup, which holds no records.
	s.Run("restore_by_timestamp", func() {
		s.emptyNamespace(serverNamespace)
		before := s.restoreJobIDs()
		status := s.restoreToTime(e, time.Now(), dto.RestoreModeFuzzy)
		s.Equal(dto.RestoreSuccess, status.Status)
		s.Len(s.restoreJobIDs(), len(before)+2, "one server job for the full backup and one for the second incremental")
		// The chain is the full backup and the second incremental: the first incremental is skipped.
		s.Run("inserted_records", func() {
			s.Equal(uint64(2), status.InsertedRecords)
		})
		s.Empty(status.Error)
		s.assertRecordsIn(s.client, serverNamespace, []int{1, 2})
	})
}
