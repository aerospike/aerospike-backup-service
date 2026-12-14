//go:build integration

package integration

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
)

// TestClusterConfiguration (B15) backs up with the policy's with-cluster-configuration on, and
// retrieves the node's configuration from the full backup through GET /v1/retrieve/configuration.
// ABS generates the file from the node's live settings, so it holds the node's cluster name and
// namespaces, not its configuration file as written.
func (s *BackupSuite) TestClusterConfiguration() {
	s.T().Skip("no ticket yet: the schemas in modules/schema stop at 8.1.1, so ABS cannot generate the " +
		"configuration of an 8.1.2 node (unsupported version) and the retrieval answers 500")

	e := s.setupEnv(func(c *dto.Config) {
		c.BackupPolicies[policyName].WithClusterConfig = new(true)
	})
	s.triggerFullBackup(e)
	s.waitForFullBackup(e)

	// ABS writes the configuration after the backup is listed.
	name, content := s.retrieveClusterConfiguration(e, backupTimeout)
	s.Require().NotEmpty(name)
	s.Regexp(`cluster-name\s+docker\n`, content)
	s.Contains(content, "namespace "+namespace+" {")
	s.Contains(content, "namespace "+secondNamespace+" {")
}
