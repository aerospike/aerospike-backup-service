package aerospike

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// NamespaceResolver selects configured namespaces or discovers them from a routine's source cluster.
type NamespaceResolver interface {
	// ResolveNamespaces returns the list of namespaces to back up for the routine.
	ResolveNamespaces(
		ctx context.Context,
		routine *model.BackupRoutine,
		logger *slog.Logger,
	) ([]string, error)
}

type clusterNamespaceResolver struct {
	clientManager ClientManager
}

func NewNamespaceResolver(clientManager ClientManager) NamespaceResolver {
	return &clusterNamespaceResolver{
		clientManager: clientManager,
	}
}

func (r *clusterNamespaceResolver) ResolveNamespaces(
	ctx context.Context,
	routine *model.BackupRoutine,
	logger *slog.Logger,
) ([]string, error) {
	return routine.Scope.Resolve(ctx, func(ctx context.Context) ([]string, error) {
		return r.clusterNamespaces(ctx, routine, logger)
	})
}

// clusterNamespaces lists the namespaces of the routine's source cluster.
func (r *clusterNamespaceResolver) clusterNamespaces(
	ctx context.Context,
	routine *model.BackupRoutine,
	logger *slog.Logger,
) ([]string, error) {
	client, err := r.clientManager.GetClient(ctx, routine.SourceCluster, logger)
	if err != nil {
		return nil, fmt.Errorf("failed to get backup client: %w", err)
	}
	defer r.clientManager.Close(client)

	namespaces, err := client.InfoClient().GetNamespacesList(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve namespaces from source cluster: %w", err)
	}

	return namespaces, nil
}
