package model

import (
	"fmt"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/cron"
)

// BackupRoutine represents a scheduled backup operation routine.
type BackupRoutine struct {
	// The unique name of the routine (key in routines map).
	Name string

	// The corresponding backup policy. Not nil.
	BackupPolicy *BackupPolicy
	// The corresponding source cluster. Not nil.
	SourceCluster *AerospikeCluster
	// The corresponding storage provider configuration. Not nil.
	Storage Storage
	// The Secret Agent configuration for the routine (optional).
	SecretAgent *SecretAgent
	// The interval for full backup as a cron expression string.
	IntervalCron string
	// The interval for incremental backup as a cron expression string (optional).
	IncrIntervalCron string
	// Timezone is this routine's schedule timezone. Resolved is inherited from
	// service.backup.schedule-timezone when Configured is empty.
	Timezone Location
	// The list of the namespaces to back up (optional, empty list implies backup up whole cluster).
	Namespaces []string
	// The list of backup set names (optional, an empty list implies backing up all sets).
	SetList []string
	// The list of backup bin names (optional, an empty list implies backing up all bins).
	BinList []string
	// A list of Aerospike Server rack IDs to use when reading records for a backup.
	RackList []int
	// Back up list of partition filters. Partition filters can be ranges or individual partitions.
	// Default number of partitions to back up: 0 to 4095: all partitions.
	PartitionList string
	// NodeList contains a list of nodes to back up.
	NodeList []string
	// Base64 encoded filter expression used in each scan call for partial backup.
	FilterExpression string
	// Whether scheduled backups of this routine are disabled. On-demand backups can still be triggered.
	Disabled bool
}

type Schedule = cron.Schedule

// FullSchedule returns the schedule the routine's full backups run on.
func (r *BackupRoutine) FullSchedule() Schedule {
	return cron.NewSchedule(r.IntervalCron, r.Timezone.ResolvedLocation())
}

// IncrementalSchedule returns the schedule the routine's incremental backups run on.
// Incremental backups are optional: the returned schedule is unset when none is configured.
func (r *BackupRoutine) IncrementalSchedule() Schedule {
	return cron.NewSchedule(r.IncrIntervalCron, r.Timezone.ResolvedLocation())
}

// HasIncrementalSchedule reports whether the routine runs incremental backups.
func (r *BackupRoutine) HasIncrementalSchedule() bool {
	return r.IncrIntervalCron != ""
}

// BacksUpWholeCluster reports whether the routine backs up every namespace of its source
// cluster rather than a configured list. Such a routine discovers the namespaces from the
// cluster when a backup runs, so its Namespaces field says nothing about what it touches.
func (r *BackupRoutine) BacksUpWholeCluster() bool {
	return len(r.Namespaces) == 0
}

// NextRun returns the next full backup time and, when the routine has an incremental
// schedule, the next incremental backup time alongside it.
func (r *BackupRoutine) NextRun() (*BackupTime, error) {
	nextFullBackup, err := r.FullSchedule().NextTrigger()
	if err != nil {
		return nil, fmt.Errorf("failed to parse full backup cron: %w", err)
	}

	if !r.HasIncrementalSchedule() {
		return NewFullBackupTime(nextFullBackup), nil
	}

	nextIncrementalBackup, err := r.IncrementalSchedule().NextTrigger()
	if err != nil {
		return nil, fmt.Errorf("failed to parse incremental backup cron: %w", err)
	}

	return NewBackupTime(nextFullBackup, nextIncrementalBackup), nil
}
