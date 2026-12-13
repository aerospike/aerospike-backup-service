package handlers

import (
	servertls "github.com/aerospike/aerospike-backup-service/v3/internal/server/tlsconfig"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"go.uber.org/mock/gomock"
)

func newMockTLSProber(ctrl *gomock.Controller) *servertls.MockProber {
	prober := servertls.NewMockProber(ctrl)
	prober.EXPECT().Probe(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	return prober
}

type validTestBackupEntities struct {
	policyName  string
	clusterName string
	storageName string
	routineName string
	policy      *model.BackupPolicy
	cluster     *model.AerospikeCluster
	storage     model.Storage
}

func addValidBackupConfig(svc *Service) validTestBackupEntities {
	return addValidBackupRoutine(svc, "routine1", false)
}

func addValidBackupRoutine(svc *Service, routineName string, disabled bool) validTestBackupEntities {
	entities := validTestBackupEntities{
		policyName:  "test-policy",
		clusterName: "cluster1",
		storageName: "storage1",
		routineName: routineName,
		policy:      &model.BackupPolicy{Parallel: new(8)},
		cluster: &model.AerospikeCluster{
			SeedNodes: []model.SeedNode{{HostName: "localhost", Port: 3000}},
		},
		storage: &model.LocalStorage{Path: "/tmp/backup"},
	}

	_ = svc.config.AddPolicy(entities.policyName, entities.policy)
	_ = svc.config.AddCluster(entities.clusterName, entities.cluster)
	_ = svc.config.AddStorage(entities.storageName, entities.storage)

	routine := &model.BackupRoutine{
		Name:          routineName,
		BackupPolicy:  entities.policy,
		SourceCluster: entities.cluster,
		Storage:       entities.storage,
		IntervalCron:  "@yearly",
		Scope:         model.WholeCluster{},
		Disabled:      disabled,
	}
	_ = svc.config.AddRoutine(routine)

	return entities
}

// namedRoutine returns a routine with only a name, backing up the whole cluster.
func namedRoutine(name string) *model.BackupRoutine {
	return &model.BackupRoutine{Name: name, Scope: model.WholeCluster{}}
}
