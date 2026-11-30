package serverbackup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service/aerospike"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/collections"
	"github.com/aerospike/backup-go"
)

// restoreManager restores server backups. It asks the server to run one restore job for each
// namespace. The embedded holder keeps the jobs and answers the status, cancel and listing calls.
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
	jobID, ctx := m.NewJob()

	logger := slog.With(slog.Any("jobId", jobID))
	logger.Info("New restore job", slog.Any("path", request.BackupDataPath))

	go func() {
		m.FinishJob(jobID, m.restoreBackup(ctx, request, jobID, logger), logger)
	}()

	return jobID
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

	client, err := m.clientManager.GetClient(ctx, &request.DestinationCluster, nil, logger)
	if err != nil {
		return err
	}
	defer m.clientManager.Close(client)

	if err := m.validator.ValidatePath(ctx, request, client.InfoClient(), backups); err != nil {
		return err
	}

	nsLogger := logger.With(slog.String("namespace", details.Namespace))

	return m.restoreChain(ctx, client.InfoClient(), jobID, request.Policy, backups, nsLogger)
}

// RestoreByTime starts, in the background, the restore of the routine's namespaces to the
// request's time. The chain of each namespace is restored by one server restore job.
func (m *restoreManager) RestoreByTime(request *model.RestoreTimestampRequest) model.RestoreJobID {
	jobID, ctx := m.NewJob()

	logger := slog.With(slog.Any("jobId", jobID))
	logger.Info("New restore by time job",
		slog.String("routine", request.RoutineName),
		slog.Any("timestamp", request.Time))

	go func() {
		m.FinishJob(jobID, m.restoreToTime(ctx, request, jobID, logger), logger)
	}()

	return jobID
}

func (m *restoreManager) restoreToTime(
	ctx context.Context,
	request *model.RestoreTimestampRequest,
	jobID model.RestoreJobID,
	logger *slog.Logger,
) error {
	unlock := readLockRoutine(m.routineStorage, request.RoutineName, logger)
	defer unlock()

	// Restore reads no counts, so the chains are built from one listing of the routine's backups.
	backups, err := m.catalog.AllBackups(ctx, request.Storage, request.RoutineName)
	if err != nil {
		return fmt.Errorf("failed to read the backups of routine %s: %w", request.RoutineName, err)
	}

	chains, err := service.RestoreChains(backups, request.Time)
	if err != nil {
		return err
	}

	if err := checkChains(chains); err != nil {
		return err
	}

	service.LogChainGaps(chains, logger)

	client, err := m.clientManager.GetClient(ctx, &request.DestinationCluster, nil, logger)
	if err != nil {
		return fmt.Errorf("failed to get client for cluster %s: %w", request.DestinationCluster.Label(), err)
	}
	defer m.clientManager.Close(client)

	err = m.validator.ValidateTimestamp(ctx, request, client.InfoClient(), service.AllBackups(chains))
	if err != nil {
		return err
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs error
	)

	// Every namespace is restored, even when another one fails: stopping the others would leave
	// them partly restored.
	for namespace, chain := range chains {
		wg.Go(func() {
			nsLogger := logger.With(slog.String("namespace", namespace))
			err := m.restoreChain(ctx, client.InfoClient(), jobID, request.Policy, chain.Backups(), nsLogger)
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

// checkChains refuses a restore with a chain the server would refuse, before any job starts, so
// that no namespace is restored while another is refused: a chain longer than the server restores
// in one job, or a chain of more than one backup that holds a backup that is not strict, which the
// server refuses in either mode.
func checkChains(chains map[string]service.RestoreChain) error {
	for namespace, chain := range chains {
		backups := chain.Backups()
		if len(backups) > model.MaxServerRestoreChain {
			return fmt.Errorf("restore chain of namespace %s has %d backups, the server restores at most %d in one job",
				namespace, len(backups), model.MaxServerRestoreChain)
		}

		i := slices.IndexFunc(backups, func(b model.BackupDetails) bool { return !b.IsStrict() })
		if len(backups) > 1 && i >= 0 {
			return fmt.Errorf("restore chain of namespace %s holds backup %s, which is %s, and the server "+
				"restores more than one backup only when every one is strict", namespace, backups[i].Key,
				backups[i].Consistency)
		}
	}

	return nil
}

// restoreChain runs one server restore job that applies backups, the backups of one namespace
// oldest first, and waits for it to end.
func (m *restoreManager) restoreChain(
	ctx context.Context,
	infoClient backup.ServerBackupInfo,
	jobID model.RestoreJobID,
	policy model.RestorePolicy,
	backups []model.BackupDetails,
	logger *slog.Logger,
) error {
	job, err := startRestore(ctx, infoClient, policy, backups, logger)
	if err != nil {
		return err
	}

	logger.Info("Server restore started", slog.String("serverJobId", job.serverJobID))
	m.AddHandler(jobID, job)

	return job.Wait(ctx)
}
