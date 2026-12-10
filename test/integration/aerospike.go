//go:build integration

package integration

import (
	"cmp"
	_ "embed"
	"os"
	"strings"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	as "github.com/aerospike/aerospike-client-go/v8"
	"github.com/testcontainers/testcontainers-go"
	tcAerospike "github.com/testcontainers/testcontainers-go/modules/aerospike"
)

// envAerospikeImage names the image the stock nodes start, to run the tests against another
// server build, such as a nightly one.
const envAerospikeImage = "ABS_IT_AEROSPIKE_IMAGE"

// plainConfPath is where the plain node reads plainConf from.
const plainConfPath = "/etc/aerospike/plain.conf"

//nolint:gochecknoglobals // read once from the environment.
var aerospikeImage = cmp.Or(os.Getenv(envAerospikeImage), "aerospike/aerospike-server-enterprise:8.1")

// plainConf is the configuration of the plain node: the stock one, with secondNamespace added.
//
//go:embed testdata/plain_aerospike.conf
var plainConf string

// startAerospike starts an EE node with no security and the namespaces namespace and
// secondNamespace, and connects the shared client to it.
func (s *Suite) startAerospike() {
	ctx := s.T().Context()

	asContainer, err := tcAerospike.Run(ctx, aerospikeImage,
		testcontainers.WithFiles(testcontainers.ContainerFile{
			Reader:            strings.NewReader(plainConf),
			ContainerFilePath: plainConfPath,
			FileMode:          0o644,
		}),
		testcontainers.WithCmd("asd", "--config-file", plainConfPath),
	)
	s.Require().NoError(err)
	s.terminateOnCleanup(asContainer, "aerospike")

	host, err := asContainer.Host(ctx)
	s.Require().NoError(err)

	port, err := asContainer.MappedPort(ctx, "3000/tcp")
	s.Require().NoError(err)

	s.seedNode = dto.SeedNode{HostName: host, Port: dto.Port(port.Num())}

	client, err := as.NewClient(host, int(port.Num()))
	s.Require().NoError(err)
	s.T().Cleanup(client.Close)

	s.client = client
}
