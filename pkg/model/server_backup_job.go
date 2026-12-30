package model

import "time"

// ServerBackupJob is a server-side backup job of one namespace, as the server last reported it.
type ServerBackupJob struct {
	JobID     string
	Namespace string
	// State is the job state last reported, merged across the cluster's nodes: an active one while
	// the job runs, then COMPLETE, FAILED or ABORTED. A job that stopped reporting keeps its last
	// state.
	State string
	// ErrorReason is set by the server when the job failed or was aborted.
	ErrorReason string
	// AbortOrigin tells what aborted the job, as the server names it: operator, server or cluster.
	AbortOrigin string
	// StartTime is nil while the job has not started.
	StartTime *time.Time
	// FinishTime is nil while the job has not finished.
	FinishTime      *time.Time
	RecordsBackedUp uint64
	BytesBackedUp   uint64
	// RecordsReadFailed counts the records the server could not read. When it is above zero the
	// backup lacks those records, even if the job's state is COMPLETE.
	RecordsReadFailed uint64
	// Consistency is what the backup achieved. It is empty until the backup commits.
	Consistency BackupConsistency
	// FallbackReason tells why a best-effort backup fell back to fuzzy.
	FallbackReason string
}
