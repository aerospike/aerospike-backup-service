package service

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service/aerospike"
	"github.com/reugn/go-quartz/quartz"
)

const namespaceCheckTimeout = time.Minute

// ConfigApplier reschedules jobs, checks namespaces and refreshes backup history for the
// routines that a configuration change invalidated.
type ConfigApplier interface {
	// ApplyNewConfig reschedules the jobs of every invalidated routine, and for those that
	// still exist starts a namespace check and queues a history sync. It waits for neither:
	// the check warns about missing namespaces on its own, and the sync runs once the
	// registry is started.
	ApplyNewConfig(ctx context.Context)
}

// configApplier applies configuration changes by unscheduling affected cron jobs, rescheduling
// from the new config snapshot, and triggering backup-history sync for those routines.
type configApplier struct {
	mu              sync.Mutex
	backupScheduler *BackupScheduler
	registry        BackupStateRegistry
	nsValidator     aerospike.NamespaceValidator
	config          *model.Config
}

var _ ConfigApplier = (*configApplier)(nil)

// NewConfigApplier returns a ConfigApplier.
func NewConfigApplier(
	backupScheduler *BackupScheduler,
	registry BackupStateRegistry,
	nsValidator aerospike.NamespaceValidator,
	config *model.Config,
) ConfigApplier {
	return &configApplier{
		backupScheduler: backupScheduler,
		registry:        registry,
		nsValidator:     nsValidator,
		config:          config,
	}
}

// ApplyNewConfig reschedules periodic jobs, checks namespaces and rescans backup history for
// routines marked invalid in config.
func (a *configApplier) ApplyNewConfig(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Pop exactly once, so all follow-up steps (unschedule, reschedule, rescan)
	// operate on the same coherent invalidation snapshot.
	invalidatedRoutineNames := a.config.PopInvalidatedRoutineNames()
	if len(invalidatedRoutineNames) == 0 {
		return
	}

	// Quartz has no "replace these jobs atomically" API; we must do two phases:
	// 1) delete old periodic jobs for invalidated routines,
	// 2) schedule current ones.
	// Ad-hoc triggers are intentionally not touched here.
	a.clearPeriodicSchedulerJobs(invalidatedRoutineNames)

	// Missing name means the routine was deleted after invalidation:
	// it should be unscheduled only and skipped for reschedule/rescan.
	routinesToApply := a.existingRoutines(invalidatedRoutineNames)

	a.backupScheduler.ScheduleRoutines(routinesToApply)

	// Advisory: a routine whose cluster lacks a namespace is scheduled all the same and only
	// warned about, so only the routines that changed are checked, not the whole configuration.
	// The check runs aside, so an unreachable cluster delays neither startup nor the request.
	go a.validateNamespaces(ctx, routinesToApply)

	// Scan existing backups only for routines that were invalidated and still exist.
	a.registry.RequestHistorySync(routineNames(routinesToApply))
}

// validateNamespaces outlives the request that changed the configuration, so its own
// timeout bounds it instead.
func (a *configApplier) validateNamespaces(ctx context.Context, routines []*model.BackupRoutine) {
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), namespaceCheckTimeout)
	defer cancel()

	a.nsValidator.Validate(checkCtx, routines)
}

// clearPeriodicSchedulerJobs deletes only scheduled jobs that correspond to invalidated routines.
// This keeps unaffected routines untouched. and avoids full scheduler churn.
func (a *configApplier) clearPeriodicSchedulerJobs(routineNames []string) {
	keysToDelete := make([]*quartz.JobKey, 0, len(routineNames)*2)
	for _, routineName := range routineNames {
		keysToDelete = append(keysToDelete,
			jobKey(routineName, model.BackupTypeFull),
			jobKey(routineName, model.BackupTypeIncremental))
	}

	slog.Info("Delete scheduled jobs", slog.Any("keys", keysToDelete))
	for _, key := range keysToDelete {
		_ = a.backupScheduler.DeleteJob(key) // ignore errors because we delete all jobs
	}
}

func (a *configApplier) existingRoutines(routineNames []string) []*model.BackupRoutine {
	existing := make([]*model.BackupRoutine, 0, len(routineNames))
	for _, routineName := range routineNames {
		if actualRoutine, err := a.config.Routine(routineName); err == nil {
			existing = append(existing, actualRoutine)
		}
	}

	return existing
}
