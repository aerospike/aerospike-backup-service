package serverbackup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service/aerospike"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/collections"
	"github.com/aerospike/backup-go"
)

// restoreManager restores server backups. The embedded holder keeps the jobs and answers the
// status, cancel and listing calls.
type restoreManager struct {
	*service.RestoreJobsHolder

	clientManager aerospike.ClientManager
	catalog       Catalog
	validator     RestoreValidator

	// Lock per routine, shared with retention. A restore read-locks it, so that retention deletes
	// none of the routine's backups while the server reads them.
	routineStorage *collections.LockMap
}

var _ service.RestoreManager = (*restoreManager)(nil)

// NewRestoreManager returns the RestoreManager of the server backup mode. catalog lists the
// server backups to restore.
func NewRestoreManager(
	clientManager aerospike.ClientManager,
	restoreJobs *service.RestoreJobsHolder,
	catalog Catalog,
	routineStorage *collections.LockMap,
	validator RestoreValidator,
) service.RestoreManager {
	return &restoreManager{
		RestoreJobsHolder: restoreJobs,
		clientManager:     clientManager,
		catalog:           catalog,
		routineStorage:    routineStorage,
		validator:         validator,
	}
}

// Restore starts, in the background, the restore of the one backup the request names by its key.
func (m *restoreManager) Restore(request *model.RestoreRequest) model.RestoreJobID {
	return m.StartJob(
		func(logger *slog.Logger) { logger.Info("New restore job", slog.Any("path", request.BackupDataPath)) },
		func(ctx context.Context, jobID model.RestoreJobID, logger *slog.Logger) error {
			return m.restoreBackup(ctx, request, jobID, logger)
		},
	)
}

func (m *restoreManager) restoreBackup(
	ctx context.Context,
	request *model.RestoreRequest,
	jobID model.RestoreJobID,
	logger *slog.Logger,
) error {
	key := request.BackupDataPath
	// The folder of a backup ABS made is its routine's, which retention locks.
	folder, _ := splitBackupKey(key)
	unlock := readLockRoutine(m.routineStorage, folder, logger)
	defer unlock()

	details, err := m.catalog.GetBackup(ctx, request.SourceStorage, key)
	if err != nil {
		return fmt.Errorf("failed to read server backup %s: %w", key, err)
	}

	backups := []model.BackupDetails{details}

	if err := m.validator.ValidatePath(request, backups); err != nil {
		return err
	}

	client, err := m.clientManager.GetClient(ctx, &request.DestinationCluster, logger)
	if err != nil {
		return err
	}
	defer m.clientManager.Close(client)

	nsLogger := logger.With(slog.String("namespace", details.Namespace))

	return m.restoreChain(ctx, client.InfoClient(), jobID, request.Policy, backups, 1, nsLogger)
}

// RestoreByTime starts, in the background, the restore of the routine's namespaces to the request's time.
func (m *restoreManager) RestoreByTime(request *model.RestoreTimestampRequest) model.RestoreJobID {
	return m.StartJob(
		func(logger *slog.Logger) {
			logger.Info("New restore by time job",
				slog.String("routine", request.RoutineName),
				slog.Any("timestamp", request.Time))
		},
		func(ctx context.Context, jobID model.RestoreJobID, logger *slog.Logger) error {
			return m.restoreToTime(ctx, request, jobID, logger)
		},
	)
}

func (m *restoreManager) restoreToTime(
	ctx context.Context,
	request *model.RestoreTimestampRequest,
	jobID model.RestoreJobID,
	logger *slog.Logger,
) error {
	unlock := readLockRoutine(m.routineStorage, request.RoutineName, logger)
	defer unlock()

	chains, err := m.chainsToRestore(ctx, request, logger)
	if err != nil {
		return err
	}

	client, err := m.clientManager.GetClient(ctx, &request.DestinationCluster, logger)
	if err != nil {
		return fmt.Errorf("failed to get client for cluster %s: %w", request.DestinationCluster.Label(), err)
	}
	defer m.clientManager.Close(client)

	return m.restoreNamespaces(ctx, client.InfoClient(), jobID, request, chains, logger)
}

// chainsToRestore returns the chain of backups to restore for each of the routine's namespaces,
// once they pass every check that is made before any server job starts.
func (m *restoreManager) chainsToRestore(
	ctx context.Context,
	request *model.RestoreTimestampRequest,
	logger *slog.Logger,
) (map[string]service.RestoreChain, error) {
	// Restore reads no counts, so the chains are built from one listing of the routine's backups.
	backups, err := m.catalog.AllBackups(ctx, request.Storage, request.RoutineName)
	if err != nil {
		return nil, fmt.Errorf("failed to read the backups of routine %s: %w", request.RoutineName, err)
	}

	chains, err := service.RestoreChains(backups, request.Time)
	if err != nil {
		return nil, err
	}

	if err := m.validator.ValidateTimestamp(request, service.AllBackups(chains)); err != nil {
		return nil, err
	}

	if err := checkFirstJobs(chains); err != nil {
		return nil, err
	}

	service.LogSkippedNamespaces(backups, chains, logger)
	service.LogChainGaps(chains, logger)

	return chains, nil
}

// restoreNamespaces restores the chains, one namespace each, at the same time. Every namespace is
// restored, even when another one fails: stopping the others would leave them partly restored.
// Each weighs the same in the job's progress, as in a server backup.
func (m *restoreManager) restoreNamespaces(
	ctx context.Context,
	infoClient backup.ServerBackupInfo,
	jobID model.RestoreJobID,
	request *model.RestoreTimestampRequest,
	chains map[string]service.RestoreChain,
	logger *slog.Logger,
) error {
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs error
	)

	weight := 1 / float64(len(chains))
	for namespace, chain := range chains {
		wg.Go(func() {
			nsLogger := logger.With(slog.String("namespace", namespace))
			err := m.restoreInOrder(ctx, infoClient, jobID, request.Policy, chain.Backups(), weight, nsLogger)
			if err == nil {
				return
			}

			mu.Lock()
			defer mu.Unlock()

			errs = errors.Join(errs, fmt.Errorf("failed to restore routine %s, namespace %s by timestamp: %w",
				request.RoutineName, namespace, err))
		})
	}

	wg.Wait()

	return errs
}

// checkFirstJobs refuses, before any job starts, a chain whose first server restore job would
// apply more backups than the server restores in one job.
func checkFirstJobs(chains map[string]service.RestoreChain) error {
	for namespace, chain := range chains {
		if n := firstJobLen(chain.Backups()); n > model.MaxServerRestoreChain {
			return fmt.Errorf("restore chain of namespace %s starts with %d strict backups, "+
				"the server restores at most %d in one job", namespace, n, model.MaxServerRestoreChain)
		}
	}

	return nil
}

// firstJobLen returns how many backups of a chain its first server restore job applies: the full
// backup and the strict backups right after it, since a job of several takes strict backups only.
func firstJobLen(backups []model.BackupDetails) int {
	strict := 0
	for strict < len(backups) && isStrict(backups[strict]) {
		strict++
	}

	// A full backup that is not strict is the first job alone.
	return max(strict, 1)
}

// restoreInOrder restores a namespace's chain with one server restore job after another, and stops
// at the first that fails. A backup that is a job of its own applies none of the deletes it holds.
// weight is the namespace's share of the restore job's progress, which its server jobs split
// evenly.
func (m *restoreManager) restoreInOrder(
	ctx context.Context,
	infoClient backup.ServerBackupInfo,
	jobID model.RestoreJobID,
	policy model.RestorePolicy,
	backups []model.BackupDetails,
	weight float64,
	logger *slog.Logger,
) error {
	first := firstJobLen(backups)
	if first < len(backups) {
		logger.Warn("Restoring the chain one backup per server job from this backup on, which applies no deletes",
			slog.String("backup", backups[first].Key))
	}

	jobWeight := weight / float64(1+len(backups)-first)

	if err := m.restoreChain(ctx, infoClient, jobID, policy, backups[:first], jobWeight, logger); err != nil {
		return err
	}

	for i := first; i < len(backups); i++ {
		if err := m.restoreChain(ctx, infoClient, jobID, policy, backups[i:i+1], jobWeight, logger); err != nil {
			return fmt.Errorf("restored %d of the chain's backups, but not backup %s: %w", i, backups[i].Key, err)
		}
	}

	return nil
}

// restoreChain runs one server restore job that applies backups, the backups of one namespace
// oldest first, and waits for it to end. weight is the server job's share of the restore job's
// progress.
func (m *restoreManager) restoreChain(
	ctx context.Context,
	infoClient backup.ServerBackupInfo,
	jobID model.RestoreJobID,
	policy model.RestorePolicy,
	backups []model.BackupDetails,
	weight float64,
	logger *slog.Logger,
) error {
	job, err := startRestore(ctx, infoClient, policy, backups, logger)
	if err != nil {
		return err
	}

	job.weight = weight

	logger.Info("Server restore started", slog.String("serverJobId", job.serverJobID))
	m.AddHandler(jobID, job)

	return job.Wait(ctx)
}
