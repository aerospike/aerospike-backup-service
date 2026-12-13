package service

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/internal/attr"
	"github.com/aerospike/aerospike-backup-service/v3/internal/log"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/reugn/go-quartz/quartz"
)

type quartzGroup string

const (
	quartzGroupAdHoc     quartzGroup = "ad-hoc"
	quartzGroupScheduled quartzGroup = "scheduled"

	minAdHocBackupDelay = 50 * time.Millisecond
)

// JobScheduler is the part of quartz.Scheduler used to add and remove backup jobs.
type JobScheduler interface {
	// ScheduleJob registers jobDetail with the provided trigger.
	ScheduleJob(jobDetail *quartz.JobDetail, trigger quartz.Trigger) error
	// DeleteJob removes the job identified by key.
	DeleteJob(key *quartz.JobKey) error
}

// AdHocScheduler triggers a single backup outside the routine's cron schedule.
type AdHocScheduler interface {
	// TriggerAdHocFullBackup schedules one full backup run for the routine after delay.
	TriggerAdHocFullBackup(routine *model.BackupRoutine, delay time.Duration) error
	// TriggerAdHocIncrementalBackup schedules one incremental backup run for the routine after delay.
	TriggerAdHocIncrementalBackup(routine *model.BackupRoutine, delay time.Duration) error
}

// BackupScheduler wires Quartz to the backup orchestrator: periodic cron jobs, ad-hoc runs, and job deletion.
type BackupScheduler struct {
	scheduler JobScheduler
	// orchestrator runs each fired job (cron or ad-hoc) via [BackupOrchestrator.Backup].
	orchestrator BackupOrchestrator
}

var _ AdHocScheduler = (*BackupScheduler)(nil)

// NewBackupScheduler returns a BackupScheduler.
func NewBackupScheduler(
	scheduler JobScheduler,
	orchestrator BackupOrchestrator,
) *BackupScheduler {
	return &BackupScheduler{
		scheduler:    scheduler,
		orchestrator: orchestrator,
	}
}

// DeleteJob removes a scheduled job (e.g. when clearing periodic jobs on config change).
func (s *BackupScheduler) DeleteJob(key *quartz.JobKey) error {
	return s.scheduler.DeleteJob(key)
}

// ScheduleRoutines registers cron triggers for the given routines (full and optional incremental).
func (s *BackupScheduler) ScheduleRoutines(routines []*model.BackupRoutine) {
	for _, routine := range routines {
		if err := s.scheduleRoutine(routine); err != nil {
			slog.Error("Failed to schedule routine", attr.Routine(routine.Name), attr.Error(err))
		}
	}
}

// scheduleRoutine registers the full cron job and, when configured, the incremental cron job
// of one routine. A disabled routine gets none.
func (s *BackupScheduler) scheduleRoutine(routine *model.BackupRoutine) error {
	if routine.Disabled {
		slog.Debug("Skipping disabled routine", attr.Routine(routine.Name))
		return nil
	}

	if err := s.schedule(routine, cronPlan{model.BackupTypeFull, routine.FullSchedule()}); err != nil {
		return err
	}

	if !routine.HasIncrementalSchedule() {
		return nil
	}

	return s.schedule(routine, cronPlan{model.BackupTypeIncremental, routine.IncrementalSchedule()})
}

// TriggerAdHocFullBackup schedules a one-off full backup for routineName.
func (s *BackupScheduler) TriggerAdHocFullBackup(routine *model.BackupRoutine, delay time.Duration) error {
	return s.schedule(routine, adHocPlan{model.BackupTypeFull, delay})
}

// TriggerAdHocIncrementalBackup schedules a one-off incremental backup for routineName.
func (s *BackupScheduler) TriggerAdHocIncrementalBackup(routine *model.BackupRoutine, delay time.Duration) error {
	return s.schedule(routine, adHocPlan{model.BackupTypeIncremental, delay})
}

// schedule registers the backup job the plan describes for the routine.
func (s *BackupScheduler) schedule(routine *model.BackupRoutine, plan jobPlan) error {
	trigger, err := plan.trigger(routine.Name)
	if err != nil {
		return fmt.Errorf("failed to schedule %s backup: %w", plan.backupType(), err)
	}

	jobDetail := quartz.NewJobDetail(newBackupJob(s.orchestrator, routine, plan.backupType()), plan.key(routine.Name))
	if err := s.scheduler.ScheduleJob(jobDetail, trigger); err != nil {
		return fmt.Errorf("failed to schedule %s backup: %w", plan.backupType(), err)
	}

	return nil
}

// jobPlan says which backup a Quartz job of a routine runs, under which key, and when it fires.
type jobPlan interface {
	backupType() model.BackupType
	key(routineName string) *quartz.JobKey
	trigger(routineName string) (quartz.Trigger, error)
}

// cronPlan fires on the routine's cron schedule, under a stable key in the scheduled group.
type cronPlan struct {
	bt       model.BackupType
	schedule model.Schedule
}

func (p cronPlan) backupType() model.BackupType { return p.bt }

func (p cronPlan) key(routineName string) *quartz.JobKey { return jobKey(routineName, p.bt) }

func (p cronPlan) trigger(routineName string) (quartz.Trigger, error) {
	cronTrigger, err := quartz.NewCronTriggerWithLoc(p.schedule.Cron, p.schedule.Location)
	if err != nil {
		return nil, err
	}

	fireTime, err := cronTrigger.NextFireTime(time.Now().UnixNano())
	if err != nil {
		return nil, err
	}
	slog.Info("Schedule", attr.Routine(routineName), slog.Any("type", p.bt), slog.Any("nextRun", time.Unix(0, fireTime)))

	return cronTrigger, nil
}

// adHocPlan fires once, at least [minAdHocBackupDelay] from now, under a unique key in the
// ad-hoc group.
type adHocPlan struct {
	bt    model.BackupType
	delay time.Duration
}

func (p adHocPlan) backupType() model.BackupType { return p.bt }

func (p adHocPlan) key(routineName string) *quartz.JobKey { return adhocKey(routineName) }

func (p adHocPlan) trigger(string) (quartz.Trigger, error) {
	return quartz.NewRunOnceTrigger(max(p.delay, minAdHocBackupDelay)), nil
}

// NewScheduler creates a new quartz.Scheduler.
func NewScheduler(appLogger *slog.Logger) (quartz.Scheduler, error) {
	warnOnlyLogger := log.NewMinLevelLogger(appLogger, slog.LevelWarn)
	scheduler, err := quartz.NewStdScheduler(
		quartz.WithOutdatedThreshold(time.Second),
		quartz.WithLogger(schedulerLogger{warnOnlyLogger}),
		quartz.WithJobMetadata(),
	)

	return scheduler, err
}

// schedulerLogger adapts a slog.Logger to the logger quartz wants.
type schedulerLogger struct {
	*slog.Logger
}

func (l schedulerLogger) Trace(msg string, args ...any) {
	l.Debug(msg, args...)
}

// jobKey returns the stable Quartz key for a periodic full or incremental job in the scheduled group.
func jobKey(routineName string, jt model.BackupType) *quartz.JobKey {
	jobName := fmt.Sprintf("%s-%s", routineName, jt)
	return quartz.NewJobKeyWithGroup(jobName, string(quartzGroupScheduled))
}

// adhocKey builds a unique job key for a one-off backup in the ad-hoc Quartz group.
func adhocKey(name string) *quartz.JobKey {
	jobName := fmt.Sprintf("%s-adhoc-%d", name, time.Now().UnixMilli())
	return quartz.NewJobKeyWithGroup(jobName, string(quartzGroupAdHoc))
}
