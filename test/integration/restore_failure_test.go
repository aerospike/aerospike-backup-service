//go:build integration

package integration

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
)

// TestRestoreFailure (B13) starts restores that cannot succeed: from a backup path that does not
// exist, and into a cluster nothing listens for. Each job ends FAILURE with an error, and the
// failure is counted.
func (s *BackupSuite) TestRestoreFailure() {
	s.seedRecords(randomAges())
	e := s.setupEnv()
	s.triggerFullBackup(e)
	backup := s.waitForFullBackup(e)

	s.Run("missing_path", func() {
		s.assertRestoreFails(e, defaultRestoreRequest(routineName+"/backup/1000000000000/data/"+namespace))
	})

	s.Run("unreachable_cluster", func() {
		request := defaultRestoreRequest(backup.Key)
		request.DestinationClusterConfig = dto.DestinationClusterConfig{Cluster: &dto.AerospikeCluster{
			SeedNodes:   []dto.SeedNode{{HostName: s.seedNode.HostName, Port: dto.Port(s.freeHostPort())}},
			ConnTimeout: new(int64(1000)),
		}}
		s.assertRestoreFails(e, request)
	})
}
