package model

// BackupConsistency is how consistent a server-side backup is or, in a backup policy, must be. A
// backup is strict or fuzzy; only a policy asks for best-effort.
type BackupConsistency string

const (
	// BackupConsistencyStrict backs up every record as of one point in time.
	BackupConsistencyStrict BackupConsistency = "strict"
	// BackupConsistencyBestEffort tries a strict backup, and keeps it as a fuzzy one when it fails
	// after the base scan is complete. Only a backup policy asks for it; a backup is never
	// best-effort.
	BackupConsistencyBestEffort BackupConsistency = "best-effort"
	// BackupConsistencyFuzzy runs the base scan only, so each record is as of when it was read.
	BackupConsistencyFuzzy BackupConsistency = "fuzzy"
)
