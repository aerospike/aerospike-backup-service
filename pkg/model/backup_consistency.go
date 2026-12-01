package model

// BackupConsistency is how consistent a server-side backup is.
type BackupConsistency string

const (
	// BackupConsistencyStrict backs up every record as of one point in time.
	BackupConsistencyStrict BackupConsistency = "strict"
	// BackupConsistencyFuzzy runs the base scan only, so each record is as of when it was read.
	BackupConsistencyFuzzy BackupConsistency = "fuzzy"
)
