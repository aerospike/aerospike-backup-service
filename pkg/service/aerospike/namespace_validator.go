package aerospike

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/aerospike/aerospike-backup-service/v3/internal/attr"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// NamespaceValidator checks whether routines reference namespaces
// that exist in their respective Aerospike source clusters.
// Validation is advisory: missing namespaces are reported without rejecting configuration.
type NamespaceValidator interface {
	// Validate checks the namespaces of the given routines against their source clusters.
	Validate(ctx context.Context, routines []*model.BackupRoutine)
}

type namespaceValidator struct {
	clientManager ClientManager
}

var _ NamespaceValidator = (*namespaceValidator)(nil)

func NewNamespaceValidator(cm ClientManager) NamespaceValidator {
	return &namespaceValidator{clientManager: cm}
}

// NamespacesByRoutine stores list of namespaces missing in each routine.
type NamespacesByRoutine map[string][]string

func (nv *namespaceValidator) Validate(ctx context.Context, routines []*model.BackupRoutine) {
	byName := make(map[string]*model.BackupRoutine, len(routines))
	for _, r := range routines {
		byName[r.Name] = r
	}

	missing := nv.findMissingNamespaces(ctx, byName)

	for routine, namespaces := range missing {
		slog.Warn("Namespaces referenced by routine are missing in the cluster",
			attr.Routine(routine),
			slog.Any("missingNamespaces", namespaces),
		)
	}
}

func (nv *namespaceValidator) findMissingNamespaces(
	ctx context.Context,
	routines map[string]*model.BackupRoutine,
) NamespacesByRoutine {
	listers := make(map[*model.AerospikeCluster]func(context.Context) ([]string, error), len(routines))
	for _, r := range routines {
		listers[r.SourceCluster] = nv.onceLister(r.SourceCluster)
	}

	result := make(NamespacesByRoutine)
	for name, r := range routines {
		missing, err := r.Scope.Missing(ctx, listers[r.SourceCluster])
		if err != nil {
			continue // no data for this cluster; the lister logged it
		}
		if len(missing) > 0 {
			result[name] = missing
		}
	}

	return result
}

// onceLister returns a lister of the cluster's namespaces that asks the cluster once, however
// many routines call it, and logs a failure once. Routines that back up the whole cluster
// never call it, so their clusters are not asked.
func (nv *namespaceValidator) onceLister(cluster *model.AerospikeCluster) func(context.Context) ([]string, error) {
	var (
		once       sync.Once
		namespaces []string
		err        error
	)

	return func(ctx context.Context) ([]string, error) {
		once.Do(func() {
			namespaces, err = nv.fetchClusterNamespaces(ctx, cluster)
			if err != nil {
				slog.Error("Failed to fetch namespaces for cluster", attr.Error(err))
			}
		})

		return namespaces, err
	}
}

// fetchClusterNamespaces gets the namespace list from the given cluster.
func (nv *namespaceValidator) fetchClusterNamespaces(
	ctx context.Context,
	cluster *model.AerospikeCluster,
) ([]string, error) {
	client, err := nv.clientManager.GetClient(ctx, cluster, slog.Default())
	if err != nil {
		return nil, fmt.Errorf("failed to connect to cluster: %w", err)
	}
	defer nv.clientManager.Close(client)

	namespaces, err := client.InfoClient().GetNamespacesList(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve namespaces: %w", err)
	}

	return namespaces, nil
}
