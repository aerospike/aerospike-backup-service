package aerospike

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/aerospike/aerospike-backup-service/v3/internal/attr"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/collections"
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
	clusters := nv.collectClusters(routines)
	namespacesByCluster := nv.fetchNamespacesByCluster(ctx, clusters)
	return nv.diffRoutineNamespaces(routines, namespacesByCluster)
}

// collectClusters gathers unique clusters referenced by routines that actually need validation.
func (nv *namespaceValidator) collectClusters(
	routines map[string]*model.BackupRoutine,
) map[*model.AerospikeCluster]struct{} {
	clusters := make(map[*model.AerospikeCluster]struct{})
	for _, r := range routines {
		if r.BacksUpWholeCluster() {
			continue // no configured list to check against the cluster's namespaces
		}
		clusters[r.SourceCluster] = struct{}{}
	}

	return clusters
}

// fetchNamespacesByCluster fetches namespaces for each cluster.
func (nv *namespaceValidator) fetchNamespacesByCluster(
	ctx context.Context,
	clusters map[*model.AerospikeCluster]struct{},
) map[*model.AerospikeCluster][]string {
	namespacesByCluster := make(map[*model.AerospikeCluster][]string, len(clusters))
	for cluster := range clusters {
		namespaces, err := nv.fetchClusterNamespaces(ctx, cluster)
		if err != nil {
			slog.Error("Failed to fetch namespaces for cluster", attr.Error(err))
			continue
		}
		namespacesByCluster[cluster] = namespaces
	}

	return namespacesByCluster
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

// diffRoutineNamespaces returns a map of routines to missing namespaces.
func (nv *namespaceValidator) diffRoutineNamespaces(
	routines map[string]*model.BackupRoutine,
	namespacesByCluster map[*model.AerospikeCluster][]string,
) NamespacesByRoutine {
	result := make(NamespacesByRoutine)
	for name, r := range routines {
		if r.BacksUpWholeCluster() {
			continue
		}
		clusterNamespaces, ok := namespacesByCluster[r.SourceCluster]
		if !ok {
			continue // no data for this cluster; warning already logged
		}

		missing := collections.MissingElements(r.Namespaces, clusterNamespaces)
		if len(missing) > 0 {
			result[name] = missing
		}
	}

	return result
}
