//go:build integration

package integration

import (
	"slices"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestRetention (B9) keeps one full backup. A second full backup expires the first one and the
// incremental backup on top of it: both are gone from the storage folder and the listings, and the
// new full backup stays.
func (s *BackupSuite) TestRetention() {
	storagePath := s.T().TempDir()
	e := s.setupEnv(func(c *dto.Config) {
		c.Storage[storageName].LocalStorage.Path = dto.Path(storagePath)
		c.BackupPolicies[policyName].RetentionPolicy = &dto.RetentionPolicy{FullBackups: new(1)}
	})

	s.seedRecords(randomAges())
	s.triggerFullBackup(e)
	oldFull := s.waitForFullBackup(e)

	s.seedRecords([]int{1})
	s.triggerIncrementalBackup(e)
	oldIncremental := s.waitForIncrementalBackup(e)
	s.Require().True(s.backupStored(storagePath, oldFull.Key), "the first full backup is not in storage")
	s.Require().True(s.backupStored(storagePath, oldIncremental.Key), "the incremental backup is not in storage")

	s.triggerFullBackup(e)
	newFull := s.waitForFullBackup(e)

	// Retention runs in the background after a full backup succeeds.
	expired := []string{oldFull.Key, oldIncremental.Key}
	ok := s.eventually(backupTimeout, pollInterval, func() bool {
		return !slices.ContainsFunc(expired, func(key string) bool { return s.backupStored(storagePath, key) })
	})
	s.Require().True(ok, "the expired backups are still in storage")

	s.True(s.backupStored(storagePath, newFull.Key), "the kept full backup is gone from storage")
	s.Equal([]string{newFull.Key}, backupKeys(s.getBackups(e, model.BackupTypeFull)), "full backups listed")
	s.Empty(s.getBackups(e, model.BackupTypeIncremental), "incremental backups listed")
}
