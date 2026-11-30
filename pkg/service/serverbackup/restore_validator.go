package serverbackup

import (
	"context"
	"fmt"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/backup-go"
)

// RestoreValidator checks whether a server restore can run, before the server is asked to run it.
type RestoreValidator interface {
	// ValidatePath validates the restore of the one backup a request names by its key.
	ValidatePath(
		ctx context.Context,
		request *model.RestoreRequest,
		infoGetter backup.InfoGetter,
		backups []model.BackupDetails,
	) error
	// ValidateTimestamp validates a restore to a point in time over the backups it would apply.
	ValidateTimestamp(
		ctx context.Context,
		request *model.RestoreTimestampRequest,
		infoGetter backup.InfoGetter,
		backups []model.BackupDetails,
	) error
}

// restoreValidator refuses a restore that the server would refuse only after it has cleared the
// destination namespace.
type restoreValidator struct{}

var _ RestoreValidator = restoreValidator{}

// NewRestoreValidator returns the RestoreValidator of the server backup mode.
func NewRestoreValidator() RestoreValidator {
	return restoreValidator{}
}

func (restoreValidator) ValidatePath(
	_ context.Context, request *model.RestoreRequest, _ backup.InfoGetter, backups []model.BackupDetails,
) error {
	return checkStrictSources(request.Policy.Mode, backups)
}

func (restoreValidator) ValidateTimestamp(
	_ context.Context, request *model.RestoreTimestampRequest, _ backup.InfoGetter, backups []model.BackupDetails,
) error {
	return checkStrictSources(request.Policy.Mode, backups)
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
