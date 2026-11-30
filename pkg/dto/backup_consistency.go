package dto

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// BackupConsistency is how consistent a server-side backup must be.
// @Description BackupConsistency is how consistent a server-side backup must be.
type BackupConsistency string

const (
	// BackupConsistencyStrict backs up every record as of one point in time.
	BackupConsistencyStrict BackupConsistency = "strict"
	// BackupConsistencyBestEffort tries a strict backup, and keeps it as a fuzzy one when it fails
	// after the base scan is complete.
	BackupConsistencyBestEffort BackupConsistency = "best-effort"
	// BackupConsistencyFuzzy runs the base scan only.
	BackupConsistencyFuzzy BackupConsistency = "fuzzy"
)

var backupConsistencies = []BackupConsistency{
	BackupConsistencyStrict, BackupConsistencyBestEffort, BackupConsistencyFuzzy,
}

// Validate checks that the backup consistency is supported.
func (c BackupConsistency) Validate() error {
	if _, ok := canonicalEnum(c, backupConsistencies); ok {
		return nil
	}

	return errValidationInvalidValue("consistency", c, backupConsistencies)
}

// ToModel converts the DTO backup consistency to the model type.
func (c BackupConsistency) ToModel() model.BackupConsistency {
	canonical, _ := canonicalEnum(c, backupConsistencies)
	return model.BackupConsistency(canonical)
}
