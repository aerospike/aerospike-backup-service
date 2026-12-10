//go:build integration

package integration

import (
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// TestBackupMultipleNamespaces (B7) backs up a routine that lists both namespaces of the node, and
// one that lists none, which means all of them. Each lists one full backup per namespace; a
// restore by timestamp brings both namespaces back, and a restore by path of one namespace's
// backup brings back that namespace alone. Scan mode has no restore by timestamp of one namespace
// of a routine: a namespace remap must cover every namespace restored.
func (s *BackupSuite) TestBackupMultipleNamespaces() {
	routines := map[string][]dto.NamespaceName{
		"listed": {namespace, secondNamespace},
		"all":    {},
	}

	for name, namespaces := range routines {
		s.Run(name, func() {
			s.truncateNamespaces()
			ages := map[string][]int{namespace: randomAges(), secondNamespace: randomAges()}
			for ns, nsAges := range ages {
				s.seedRecordsIn(s.client, ns, nsAges)
			}

			e := s.setupEnv(func(c *dto.Config) {
				c.BackupRoutines[routineName].Namespaces = new(namespaces)
			})
			s.triggerFullBackup(e)
			s.waitForMetricBackupSuccessEvent(e, model.BackupTypeFull, e.successesBeforeTrigger[model.BackupTypeFull])

			backups := make(map[string]dto.BackupDetails)
			for _, backup := range s.getBackups(e, model.BackupTypeFull) {
				backups[backup.Namespace] = backup
			}
			s.Require().Len(backups, len(ages), "one full backup per namespace")
			for ns, nsAges := range ages {
				s.Require().Contains(backups, ns, "namespace %s not backed up", ns)
				s.Equal(uint64(len(nsAges)), backups[ns].RecordCount, "records of namespace %s", ns)
			}

			s.Run("restore_by_timestamp", func() {
				s.truncateNamespaces()
				status := s.restoreByTimestamp(e, time.Now())

				s.Equal(uint64(len(ages[namespace])+len(ages[secondNamespace])), status.InsertedRecords)
				for ns, nsAges := range ages {
					s.assertRecordsIn(s.client, ns, nsAges)
				}
			})

			s.Run("restore_one_namespace", func() {
				s.truncateNamespaces()
				status := s.restoreByPath(e, defaultRestoreRequest(backups[secondNamespace].Key))

				s.Equal(uint64(len(ages[secondNamespace])), status.InsertedRecords)
				s.assertRecordsIn(s.client, secondNamespace, ages[secondNamespace])
				s.Zero(s.recordCount(namespace), "the restore of namespace %s wrote into %s", secondNamespace, namespace)
			})
		})
	}
}
