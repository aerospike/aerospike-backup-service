package serverbackup

import (
	"fmt"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// RestoreValidator checks whether a server restore can run, before the server is asked to run it.
type RestoreValidator interface {
	// ValidatePath validates the restore of the one backup a request names by its key.
	ValidatePath(request *model.RestoreRequest, backups []model.BackupDetails) error
	// ValidateTimestamp validates a restore to a point in time over the backups it would apply.
	ValidateTimestamp(request *model.RestoreTimestampRequest, backups []model.BackupDetails) error
}

// restoreValidator refuses a strict restore that would clear the destination namespace without
// restoring all of it.
type restoreValidator struct{}

var _ RestoreValidator = restoreValidator{}

// NewRestoreValidator returns the RestoreValidator of the server backup mode.
func NewRestoreValidator() RestoreValidator {
	return restoreValidator{}
}

func (restoreValidator) ValidatePath(request *model.RestoreRequest, backups []model.BackupDetails) error {
	if err := checkStrictSources(request.Policy.Mode, backups); err != nil {
		return err
	}

	return checkNotIncremental(request.Policy.Mode, backups)
}

func (restoreValidator) ValidateTimestamp(request *model.RestoreTimestampRequest, backups []model.BackupDetails) error {
	return checkStrictSources(request.Policy.Mode, backups)
}

// checkNotIncremental refuses a strict restore of an incremental backup on its own, which the
// server runs: it clears the namespace and loads only the backup's changes.
func checkNotIncremental(mode model.RestoreMode, backups []model.BackupDetails) error {
	if mode != model.RestoreModeStrict {
		return nil
	}

	for _, b := range backups {
		if b.BackupType() == model.BackupTypeIncremental {
			return fmt.Errorf("backup %s is incremental, and mode %q would clear the namespace and load its "+
				"changes only; restore by timestamp, or restore it in mode %q",
				b.Key, model.RestoreModeStrict, model.RestoreModeFuzzy)
		}
	}

	return nil
}

// checkStrictSources refuses a strict restore of a backup that is not strict, which the server
// refuses only once the namespace is cleared.
func checkStrictSources(mode model.RestoreMode, backups []model.BackupDetails) error {
	if mode != model.RestoreModeStrict {
		return nil
	}

	for _, b := range backups {
		if !isStrict(b) {
			return fmt.Errorf("backup %s is %s, and mode %q restores strict backups only; "+
				"restore it by path in mode %q", b.Key, b.Consistency, model.RestoreModeStrict, model.RestoreModeFuzzy)
		}
	}

	return nil
}

// isStrict reports whether the server-side backup is strict. A backup without a recorded consistency
// counts as strict, as the server treats it.
func isStrict(b model.BackupDetails) bool {
	return b.Consistency == "" || b.Consistency == model.BackupConsistencyStrict
}
