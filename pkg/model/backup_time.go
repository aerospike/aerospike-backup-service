package model

import (
	"fmt"
	"time"
)

// BackupTime stores execution timestamps for both full and incremental backups. It is not
// changed after construction.
type BackupTime struct {
	// Last time the Full backup was performed.
	full *time.Time
	// Last time the Incremental backup was performed.
	incremental *time.Time
}

func NewBackupTime(lastFullBackup time.Time, lastIncrBackup time.Time) *BackupTime {
	return &BackupTime{
		full:        &lastFullBackup,
		incremental: &lastIncrBackup,
	}
}

func NewFullBackupTime(lastFullBackup time.Time) *BackupTime {
	return &BackupTime{
		full: &lastFullBackup,
	}
}

func NewNoBackupTime() *BackupTime {
	return &BackupTime{}
}

func (r *BackupTime) NoFullBackup() bool {
	return r.full == nil
}

func (r *BackupTime) LatestRun() *time.Time {
	if r.incremental != nil && r.full != nil && r.incremental.After(*r.full) {
		return r.incremental
	}
	return r.full
}

func (r *BackupTime) FullBackupTime() *time.Time {
	return r.full
}

func (r *BackupTime) IncrementalBackupTime() *time.Time {
	return r.incremental
}

func (r *BackupTime) String() string {
	full := "never"
	if r.full != nil {
		full = r.full.Format(time.RFC3339)
	}

	incremental := "never"
	if r.incremental != nil {
		incremental = r.incremental.Format(time.RFC3339)
	}

	return fmt.Sprintf("Full: %s, Incremental: %s", full, incremental)
}
