//go:build integration

package integration

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/internal/app"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	as "github.com/aerospike/aerospike-client-go/v8"
	listermodels "github.com/aerospike/backup-go/pkg/server/lister/models"
)

// TestServerSetList backs up with a routine set-list of two of three sets and checks that only
// those sets are restored.
func (s *ServerBackupSuite) TestServerSetList() {
	s.putRecord("setA", as.BinMap{ageBin: 1})
	s.putRecord("setB", as.BinMap{ageBin: 2})
	s.putRecord("setC", as.BinMap{ageBin: 3})

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupRoutines[routineName].SetList = []string{"setA", "setC"}
	}, fuzzyBackups)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.restoreFuzzyIntoEmpty(e, backup.Key)

	s.Equal(as.BinMap{ageBin: 1}, s.recordBins("setA", 0), "setA record")
	s.Equal(as.BinMap{ageBin: 3}, s.recordBins("setC", 0), "setC record")
	s.Nil(s.recordBins("setB", 0), "setB record backed up")
}

// TestServerBinList backs up with a routine bin-list of two of three bins and checks that only
// those bins are restored.
func (s *ServerBackupSuite) TestServerBinList() {
	s.putRecord(setName, as.BinMap{ageBin: 1, "name": "one", "city": "Haifa"})

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupRoutines[routineName].BinList = []string{ageBin, "city"}
	}, fuzzyBackups)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.restoreFuzzyIntoEmpty(e, backup.Key)

	bins := s.recordBins(setName, 0)
	s.Require().NotNil(bins, "record not restored")
	s.Equal(as.BinMap{ageBin: 1, "city": "Haifa"}, bins, "bins outside bin-list backed up, or listed bins lost")
}

// TestServerFilterExpression backs up with a routine filter-exp of age > 25 and checks that only
// the matching records are restored.
func (s *ServerBackupSuite) TestServerFilterExpression() {
	ages := []int{10, 20, 30, 40}

	filterExpression, err := as.ExpGreater(as.ExpIntBin(ageBin), as.ExpIntVal(25)).Base64()
	s.Require().NoError(err)

	s.seedRecordsIn(s.client, serverNamespace, ages)

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupRoutines[routineName].FilterExpression = filterExpression
	}, fuzzyBackups)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)
	s.restoreFuzzyIntoEmpty(e, backup.Key)

	for key, age := range ages {
		bins := s.recordBins(setName, key)
		if age > 25 {
			s.NotNil(bins, "matching record %d not restored", key)
			continue
		}

		s.Nil(bins, "record %d with age %d does not match the filter but was backed up", key, age)
	}
}

// TestServerNoIndexes backs up an index with the policy's no-indexes set, drops the index, and
// checks that restoring the backup does not create it again.
func (s *ServerBackupSuite) TestServerNoIndexes() {
	task, err := s.client.CreateIndex(nil, serverNamespace, setName, "age_sidx", ageBin, as.NUMERIC)
	s.Require().NoError(err)
	s.Require().NoError(<-task.OnComplete())
	// Already dropped unless the test failed before the restore.
	s.T().Cleanup(func() { _ = s.client.DropIndex(nil, serverNamespace, setName, "age_sidx") })

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].NoIndexes = new(true)
	}, fuzzyBackups)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)

	s.Require().NoError(s.client.DropIndex(nil, serverNamespace, setName, "age_sidx"))
	s.restoreFuzzyIntoEmpty(e, backup.Key)

	s.NotContains(s.indexes(), "age_sidx", "index backed up despite no-indexes")
}

// TestServerBackupLimits backs up with the policy's records-per-second, parallel and
// parallel-write, and checks that the server job ran with them as its backup-rps and its numbers
// of scan and upload threads.
func (s *ServerBackupSuite) TestServerBackupLimits() {
	s.seedRecordsIn(s.client, serverNamespace, []int{1})

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		policy := c.BackupPolicies[policyName]
		// The server takes at least 5 records per second per scan thread.
		policy.RecordsPerSecond = new(100)
		policy.Parallel = new(2)
		policy.ParallelWrite = new(3)
	}, fuzzyBackups)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)

	fields := s.backupJobFields(jobIDOf(backup.Key))
	s.Equal("100", fields["backup-rps"])
	s.Equal("2", fields["backup-worker-threads"])
	s.Equal("3", fields["backup-upload-threads"])
}

// TestServerRestoreOptions restores one backup several times, each with one restore policy
// option, and checks its effect: tps and parallel become the server job's restore-rps and number
// of worker threads, extra-ttl moves a restored record's expiry out by that much, and set-list
// restores only the sets it names, two of the backup's three. filter-exp restores only the
// records it matches, in either mode. Each strict restore clears the namespace first.
func (s *ServerBackupSuite) TestServerRestoreOptions() {
	const (
		ttl      = time.Hour
		extraTTL = 24 * time.Hour
	)

	key, err := as.NewKey(serverNamespace, setName, 0)
	s.Require().NoError(err)
	s.Require().NoError(s.client.Put(as.NewWritePolicy(0, uint32(ttl.Seconds())), key, as.BinMap{ageBin: 1}))
	s.putRecord("setA", as.BinMap{ageBin: 2})
	s.putRecord("setB", as.BinMap{ageBin: 3})

	e := s.setupEnv(s.serverBackupConfig)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)

	s.Run("tps", func() {
		before := s.restoreJobIDs()
		s.restoreStrictWithPolicy(e, backup.Key, dto.BaseRestorePolicy{Tps: new(50)})

		s.assertRecordsIn(s.client, serverNamespace, []int{1})
		s.Equal("50", s.newRestoreJobFields(before)["restore-rps"])
	})

	s.Run("parallel", func() {
		before := s.restoreJobIDs()
		s.restoreStrictWithPolicy(e, backup.Key, dto.BaseRestorePolicy{Parallel: new(3)})

		s.assertRecordsIn(s.client, serverNamespace, []int{1})
		s.Equal("3", s.newRestoreJobFields(before)["restore-worker-threads"])
	})

	s.Run("extra_ttl", func() {
		s.restoreStrictWithPolicy(e, backup.Key, dto.BaseRestorePolicy{ExtraTTL: new(int64(extraTTL.Seconds()))})

		// The extra TTL adds to what remained of the record's own TTL; time passed since it was
		// written, so it expires a little earlier than both together.
		record, err := s.client.GetHeader(nil, key)
		s.Require().NoError(err)
		expiry := time.Duration(record.Expiration) * time.Second
		s.LessOrEqual(expiry, ttl+extraTTL, "restored record expires in %s", expiry)
		s.Greater(expiry, ttl+extraTTL-10*time.Minute,
			"restored record expires in %s, want its TTL of %s plus the extra-ttl of %s", expiry, ttl, extraTTL)
	})

	s.Run("set_list", func() {
		s.restoreStrictWithPolicy(e, backup.Key, dto.BaseRestorePolicy{SetList: []string{"setA", setName}})

		s.NotNil(s.recordBins("setA", 0), "setA record not restored")
		s.NotNil(s.recordBins(setName, 0), setName+" record not restored")
		s.Nil(s.recordBins("setB", 0), "setB record restored")
	})

	// age > 1 leaves out the record of setName.
	ageFilter, err := as.ExpGreater(as.ExpIntBin(ageBin), as.ExpIntVal(1)).Base64()
	s.Require().NoError(err)
	assertFiltered := func(status dto.RestoreJobStatus) {
		s.Nil(s.recordBins(setName, 0), setName+" record restored")
		s.NotNil(s.recordBins("setA", 0), "setA record not restored")
		s.NotNil(s.recordBins("setB", 0), "setB record not restored")
		s.GreaterOrEqual(status.SkippedRecords, uint64(1), "the filtered-out record is not counted as skipped")
	}

	s.Run("filter_exp_strict", func() {
		assertFiltered(s.restoreStrictWithPolicy(e, backup.Key, dto.BaseRestorePolicy{FilterExpression: ageFilter}))
	})

	s.Run("filter_exp_fuzzy", func() {
		s.emptyNamespace(serverNamespace)

		assertFiltered(s.restoreBackup(e, backup.Key, &dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{
			Mode: dto.RestoreModeFuzzy, FilterExpression: ageFilter,
		}}))
	})
}

// TestServerRestoreCancel cancels a strict restore through POST /v1/restore/cancel while the
// server hydrates the namespace, and checks that ABS aborts the job and opens the namespace to
// clients again. The restore is throttled to keep it running until the cancel.
func (s *ServerBackupSuite) TestServerRestoreCancel() {
	const records = 50

	ages := make([]int, records)
	for i := range ages {
		ages[i] = i + 1
	}
	s.seedRecordsIn(s.client, serverNamespace, ages)

	e := s.setupEnv(s.serverBackupConfig)
	s.triggerFullBackup(e)
	backup := s.waitForFinishedBackup(e, model.BackupTypeFull)

	// Later tests restore into the namespace: open it, whatever this test leaves behind.
	s.T().Cleanup(func() { s.info("restore-open:namespace=" + serverNamespace) })

	before := s.restoreJobIDs()
	request := pathRestoreRequest(backup.Key, &dto.RestorePolicy{
		BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict, Tps: new(5)},
	})
	jobID := s.startRestore(e, e.baseURL+"/v1/restore/full", request)

	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		for id, fields := range statusRows(s.info("restore-status")) {
			if !before[id] && fields["ns_state"] == "RESTORING" {
				return true
			}
		}

		return false
	})
	s.Require().True(ok, "the server never started restoring: restore-status %s",
		s.info("restore-status"))

	statusURL := fmt.Sprintf("%s/v1/restore/status/%d", e.baseURL, jobID)
	ok = s.eventually(serverJobTimeout, pollInterval, func() bool {
		var job dto.RestoreJobStatus
		_, body := s.do(e, http.MethodGet, statusURL, nil)
		s.Require().NoError(decoder.Deserialize(&job, bytes.NewReader(body), decoder.JSON))
		s.Require().Equal(dto.RestoreRunning, job.Status, "the restore ended before it reported progress")

		return job.CurrentRestore.PercentageDone > 0 && job.CurrentRestore.EstimatedEndTime != nil
	})
	s.Require().True(ok, "the running restore reported no progress")

	status, body := s.do(e, http.MethodPost, fmt.Sprintf("%s/v1/restore/cancel/%d", e.baseURL, jobID), nil)
	s.Require().Equal(http.StatusAccepted, status, "cancel: %s", body)

	job := s.waitForRestoreEnd(e, jobID, serverJobTimeout)
	s.Equal(dto.RestoreCanceled, job.Status)
	s.NotContains(job.Error, "failed to open namespace", "the canceled restore left the namespace closed")

	key, err := as.NewKey(serverNamespace, setName, records)
	s.Require().NoError(err)
	s.NoError(s.client.Put(nil, key, as.BinMap{ageBin: 0}), "the namespace is not open to clients")
}

// TestServerMultipleNamespaces (B7) backs up a routine with an empty namespace list, which covers
// both namespaces of the node, a full and an incremental server backup each. It empties both
// namespaces and restores both chains by timestamp; the namespaces run at the same time, so the
// two cold restores overlap. Then it restores one namespace's full backup by path and checks that
// the other namespace is untouched. The routine state reports the server job of each namespace,
// matched to the backup it wrote.
func (s *ServerBackupSuite) TestServerMultipleNamespaces() {
	s.seedRecordsIn(s.client, serverNamespace, []int{1})
	s.seedRecordsIn(s.client, otherNamespace, []int{2, 5})

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupRoutines[routineName].Namespaces = new([]dto.NamespaceName{})
	})
	s.triggerFullBackup(e)
	s.waitForFinishedBackup(e, model.BackupTypeFull)

	fullBackups := s.getBackups(e, model.BackupTypeFull)
	s.Require().Len(fullBackups, 2, "one full backup per namespace")
	s.waitForLastBackup(e, model.BackupTypeFull, fullBackups[len(fullBackups)-1].Created)
	fullJobs := s.routineState(e).LastFullJobs
	namespaces := []string{serverNamespace, otherNamespace}
	s.assertCompleteJobs(fullJobs, fullBackups, namespaces, map[string]uint64{serverNamespace: 1, otherNamespace: 2})
	s.True(fullJobs[0].StartTime.Before(*fullJobs[1].FinishTime) && fullJobs[1].StartTime.Before(*fullJobs[0].FinishTime),
		"the namespaces' jobs did not run at the same time")

	s.seedRecordsIn(s.client, serverNamespace, []int{3})
	s.seedRecordsIn(s.client, otherNamespace, []int{4})
	s.triggerIncrementalBackup(e)
	s.waitForFinishedBackup(e, model.BackupTypeIncremental)

	state := s.routineState(e)
	s.assertCompleteJobs(state.LastIncrementalJobs, s.getBackups(e, model.BackupTypeIncremental), namespaces,
		map[string]uint64{serverNamespace: 1, otherNamespace: 1})
	s.Equal(fullJobs, state.LastFullJobs, "an incremental backup replaced the full backup's jobs")

	for _, namespace := range namespaces {
		s.emptyNamespace(namespace)
	}
	s.restoreStrictToTime(e, time.Now())
	s.assertRecordsIn(s.client, serverNamespace, []int{3})
	s.assertRecordsIn(s.client, otherNamespace, []int{4, 5})

	i := slices.IndexFunc(fullBackups, func(b dto.BackupDetails) bool { return b.Namespace == otherNamespace })
	s.Require().NotEqual(-1, i, "no full backup of %s", otherNamespace)
	s.seedRecordsIn(s.client, serverNamespace, []int{6})
	s.restoreBackup(e, fullBackups[i].Key,
		&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict}})
	s.assertRecordsIn(s.client, otherNamespace, []int{2, 5})
	s.assertRecordsIn(s.client, serverNamespace, []int{6})
}

// TestServerRetention keeps one full backup. After a new full backup, the expired backups are gone
// from the bucket and the listing, and the other seeded folders stay. The older backups are seeded
// directly, since retention reads only their metadata.
func (s *ServerBackupSuite) TestServerRetention() {
	storagePath := s.storagePath()
	oldFull := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	expired := []string{
		s.seedServerBackup(storagePath, listermodels.Metadata{
			BackupID: "250101T000000-ful1", Namespace: serverNamespace, Status: listermodels.BackupStatusComplete,
		}),
		s.seedServerBackup(storagePath, listermodels.Metadata{
			BackupID: "250101T010000-inc1", Namespace: serverNamespace, Status: listermodels.BackupStatusComplete,
			ModifiedAfterUnixS: oldFull.Unix(),
		}),
	}
	otherNamespaceFull := s.seedServerBackup(storagePath, listermodels.Metadata{
		BackupID: "250101T000000-baz1", Namespace: otherNamespace, Status: listermodels.BackupStatusComplete,
	})
	// Retention deletes in job-id order. These ids sort first, so a delete of them would come
	// before the expired backups are gone, which the check below waits for.
	unlisted := []string{
		s.seedUnfinishedBackup(storagePath, "241231T220000-unfn", serverNamespace),
		s.seedServerBackup(storagePath, listermodels.Metadata{
			BackupID: "241231T230000-abrt", Namespace: serverNamespace, Status: listermodels.BackupStatusAborted,
		}),
	}

	s.seedRecordsIn(s.client, serverNamespace, []int{1})

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].RetentionPolicy = &dto.RetentionPolicy{FullBackups: new(1)}
	}, fuzzyBackups)

	s.triggerFullBackup(e)
	newFull := s.waitForFinishedBackup(e, model.BackupTypeFull)

	// Retention runs in the background after the backup succeeds.
	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		return !slices.ContainsFunc(expired, func(key string) bool {
			return len(s.backupObjects(storagePath, key, "")) > 0
		})
	})
	s.Require().True(ok, "the expired backups are still in the bucket")

	kept := []string{otherNamespaceFull, newFull.Key}
	var listed []string
	for _, backup := range s.getBackups(e, model.BackupTypeFull) {
		listed = append(listed, backup.Key)
	}
	s.Equal(kept, listed, "full backups listed after retention")

	for _, key := range slices.Concat(kept, unlisted) {
		s.NotEmpty(s.backupObjects(storagePath, key, ""), "%s is gone from the bucket", key)
	}
}

// TestServerNonS3Storage configures server backup mode with local storage, which the server
// cannot write to, and expects the configuration to be rejected when it loads.
func (s *ServerBackupSuite) TestServerNonS3Storage() {
	config := s.baseConfig()
	s.serverBackupConfig(config)
	config.Storage[storageName] = &dto.Storage{LocalStorage: &dto.LocalStorage{Path: dto.Path(s.T().TempDir())}}

	configYAML, err := decoder.Marshal(config, decoder.YAML, false)
	s.Require().NoError(err)

	configPath := filepath.Join(s.T().TempDir(), "config.yml")
	s.Require().NoError(os.WriteFile(configPath, configYAML, 0o600))

	_, err = app.InitComponents(s.T().Context(), configPath, false)
	s.ErrorContains(err, "is not S3 storage")
}

// TestServerProgress checks that a running full and a running incremental backup report their
// progress through GET /v1/backups/currentBackup: the percentage never falls and climbs into the
// incremental scan's range, the number of records done grows with it, the backup lists its
// namespace's server job while that job runs, and no total is reported because the server counts
// no records to back up. The records done end between the records the
// backup must hold and twice the records it may hold: a record modified within the server's
// clock-skew margin of the backup is backed up by both its scans, and the test writes the records
// just before each backup. A backup that ends no longer shows as running.
func (s *ServerBackupSuite) TestServerProgress() {
	ages := make([]int, 20)
	for i := range ages {
		ages[i] = i + 1
	}
	s.seedRecordsIn(s.client, serverNamespace, ages)

	// The base policy's one scan thread at the server's lowest rate for it, 5 records per second,
	// backs up the records over several polls.
	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.BackupPolicies[policyName].RecordsPerSecond = new(5)
	})

	s.triggerFullBackup(e)
	// Each of the server's two scans backs up a record at most once.
	s.assertProgressClimbs(e, model.BackupTypeFull, uint64(len(ages)), 2*uint64(len(ages)))

	s.waitForLastBackup(e, model.BackupTypeFull, s.getBackups(e, model.BackupTypeFull)[0].Created)
	newAges := []int{21, 22, 23, 24, 25, 26, 27, 28, 29, 30}
	s.seedRecordsIn(s.client, serverNamespace, newAges)

	// The full backup's records were written within the margin of its start, which bounds the
	// incremental backup from below, so the incremental backup may count them too.
	s.triggerIncrementalBackup(e)
	s.assertProgressClimbs(e, model.BackupTypeIncremental, uint64(len(newAges)), 2*uint64(len(ages)+len(newAges)))
}

// TestServerBackupCancel (B11) cancels a running full backup through POST /v1/backups/cancel and
// checks that the server aborts the job, the cancel is counted, the routine state reports the abort
// and nothing is listed.
func (s *ServerBackupSuite) TestServerBackupCancel() {
	s.seedRecordsIn(s.client, serverNamespace, []int{1})

	e := s.setupEnv(s.serverBackupConfig)
	canceled := s.metricBackupEventCount(e, model.BackupTypeFull, outcomeCanceled)
	s.triggerFullBackup(e)

	ok := s.eventually(serverJobTimeout, pollInterval, func() bool { return s.routineState(e).Full != nil })
	s.Require().True(ok, "the full backup never showed as running")

	status, body := s.do(e, http.MethodPost, fmt.Sprintf("%s/v1/backups/cancel/%s", e.baseURL, routineName), nil)
	s.Require().Equal(http.StatusAccepted, status, "cancel: %s", body)

	ok = s.eventually(serverJobTimeout, pollInterval, func() bool {
		return strings.Contains(s.info("backup-status"), "state=ABORTED")
	})
	s.True(ok, "server job not aborted: backup-status %s", s.info("backup-status"))

	var jobs []dto.ServerBackupJob
	ok = s.eventually(serverJobTimeout, pollInterval, func() bool {
		jobs = s.routineState(e).LastFullJobs
		return len(jobs) > 0
	})
	s.Require().True(ok, "no server job reported for the canceled backup")
	s.Require().Len(jobs, 1, "server jobs of the canceled backup")
	s.Equal(serverNamespace, jobs[0].Namespace)
	s.Equal("ABORTED", jobs[0].State)
	s.Equal("operator", jobs[0].AbortOrigin)
	s.NotNil(jobs[0].FinishTime, "the abort ended the job")
	s.Nil(s.routineState(e).Full, "the canceled backup still shows as running")

	ok = s.eventually(serverJobTimeout, pollInterval, func() bool {
		return s.metricBackupEventCount(e, model.BackupTypeFull, outcomeCanceled) > canceled
	})
	s.Require().True(ok, "the cancel was not counted")
	s.Equal(int(canceled)+1, int(s.metricBackupEventCount(e, model.BackupTypeFull, outcomeCanceled)))

	s.Empty(s.getBackups(e, model.BackupTypeFull), "a canceled backup is listed")
}

// TestServerRestoreFailure (B13) starts strict restores that fail before any server job starts:
// from a backup key with nothing in storage, and into a cluster nothing listens on. Each job
// ends FAILURE with its cause, and the failure is counted.
func (s *ServerBackupSuite) TestServerRestoreFailure() {
	e := s.setupEnv(s.serverBackupConfig)
	storagePath := s.storagePath()
	strict := &dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeStrict}}

	s.Run("missing_path", func() {
		key := routineName + "/250101T000000-miss"
		job := s.assertRestoreFails(e, pathRestoreRequest(key, strict))
		s.Contains(job.Error, "failed to read server backup "+key)
	})

	s.Run("unreachable_cluster", func() {
		key := s.seedServerBackup(storagePath, listermodels.Metadata{
			BackupID: "250101T000000-ful1", Namespace: serverNamespace, Status: listermodels.BackupStatusComplete,
		})
		request := pathRestoreRequest(key, strict)
		request.DestinationClusterConfig = dto.DestinationClusterConfig{Cluster: &dto.AerospikeCluster{
			SeedNodes:   []dto.SeedNode{{HostName: s.seedNode.HostName, Port: dto.Port(s.freeHostPort())}},
			ConnTimeout: new(int64(1000)),
		}}
		job := s.assertRestoreFails(e, request)
		s.Contains(job.Error, "failed to connect to aerospike cluster")
	})
}

// TestServerBackupFailure backs up to a bucket that does not exist. The backup fails: the
// failure is counted, nothing shows as running, no last full backup time is set, and the routine
// state reports the server's record of the job with its reason. The server aborts a job that
// fails on a node, so the job is ABORTED by the server, unlike a canceled one (operator).
func (s *ServerBackupSuite) TestServerBackupFailure() {
	s.seedRecordsIn(s.client, serverNamespace, []int{1})

	e := s.setupEnv(s.serverBackupConfig, func(c *dto.Config) {
		c.Storage[storageName].S3Storage.Bucket = "missing-bucket"
	})
	// The metrics count the events of every test in the run, so compare against their values now.
	failures := s.metricBackupEventCount(e, model.BackupTypeFull, outcomeFailure)
	successes := s.metricBackupSuccessEventCount(e, model.BackupTypeFull)

	// Not triggerFullBackup: it lists the backups first, which the missing bucket fails.
	status, body := s.do(e, http.MethodPost, fmt.Sprintf("%s/v1/backups/full/%s", e.baseURL, routineName), nil)
	s.Require().Equal(http.StatusAccepted, status, "trigger: %s", body)

	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		return s.metricBackupEventCount(e, model.BackupTypeFull, outcomeFailure) > failures
	})
	s.Require().True(ok, "the backup did not fail")
	s.Equal(successes, s.metricBackupSuccessEventCount(e, model.BackupTypeFull), "the failed backup counted a success")

	state := s.routineState(e)
	s.Nil(state.Full, "the failed backup still shows as running")
	s.Nil(state.LastFull, "a failed backup set the last full backup time")
	s.Require().Len(state.LastFullJobs, 1, "server jobs of the failed backup")
	job := state.LastFullJobs[0]
	s.Equal(serverNamespace, job.Namespace)
	s.Equal("ABORTED", job.State)
	s.Equal("server", job.AbortOrigin)
	s.Contains(job.ErrorReason, "cannot reach or write to the backup destination")
	s.Zero(job.RecordsBackedUp)
	s.NotNil(job.FinishTime)
}
