//go:build integration

package integration

import (
	"net/http"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestConfigChangeApplied (B16) changes the configuration through the config API and applies it
// through POST /v1/config/apply after each change. A storage, a policy and a routine added this
// way back up to the new storage when triggered; rescheduled every second, the routine backs up
// on its own; deleted, a trigger of it is refused and it starts no backup.
func (s *BackupSuite) TestConfigChangeApplied() {
	const (
		storage = "apiStorage"
		policy  = "apiPolicy"
		routine = "apiRoutine"
	)

	storagePath := s.T().TempDir()
	e := s.setupEnv()

	added := &dto.BackupRoutine{
		BackupPolicy:  policy,
		SourceCluster: clusterName,
		Storage:       storage,
		IntervalCron:  "@yearly",
		Namespaces:    new([]dto.NamespaceName{namespace}),
	}
	s.addConfigEntity(e, "storage", storage, &dto.Storage{LocalStorage: &dto.LocalStorage{Path: dto.Path(storagePath)}})
	s.addConfigEntity(e, "policies", policy, &dto.BackupPolicy{Parallel: new(1)})
	s.addConfigEntity(e, "routines", routine, added)
	s.applyConfig(e)

	status, body := s.do(e, http.MethodPost, e.routineBackupsURL(routine, model.BackupTypeFull), nil)
	s.Require().Equal(http.StatusAccepted, status, "trigger the added routine: %s", body)
	triggered := s.waitForRoutineBackupAfter(e, routine, time.Time{})
	s.Require().NotNil(triggered.Storage.LocalStorage, "storage of %+v", triggered)
	s.Equal(dto.Path(storagePath), triggered.Storage.LocalStorage.Path, "the backup is not in the added storage")

	added.IntervalCron = everySecond
	updated, err := decoder.Marshal(added, decoder.JSON, false)
	s.Require().NoError(err)
	status, body = s.do(e, http.MethodPut, e.baseURL+"/v1/config/routines/"+routine, updated)
	s.Require().Equal(http.StatusOK, status, "reschedule the routine: %s", body)
	s.applyConfig(e)
	s.waitForRoutineBackupAfter(e, routine, time.Now())
	s.Require().True(s.fullBackupStartedAfter(storagePath, routine, time.Time{}), "no backup folder in the storage")

	status, body = s.do(e, http.MethodDelete, e.baseURL+"/v1/config/routines/"+routine, nil)
	s.Require().Equal(http.StatusNoContent, status, "delete the routine: %s", body)
	s.applyConfig(e)
	deleted := time.Now()

	status, body = s.do(e, http.MethodPost, e.routineBackupsURL(routine, model.BackupTypeFull), nil)
	s.Equal(http.StatusNotFound, status, "trigger of the deleted routine: %s", body)
	// A backup the scheduler started before the delete was created before it.
	s.False(s.eventually(quietPeriod, pollInterval, func() bool {
		return s.fullBackupStartedAfter(storagePath, routine, deleted)
	}), "the deleted routine backed up")
}
