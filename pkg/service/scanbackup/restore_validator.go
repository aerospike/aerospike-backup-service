package scanbackup

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	coll "github.com/aerospike/aerospike-backup-service/v3/pkg/util/collections"
	"github.com/aerospike/backup-go"
)

// RestoreValidator checks whether a restore request can run: the backup encryption must match
// the request policy, a configured namespace remap must be scoped to exactly its source
// namespace, the destination cluster must have the target namespaces, and no routine may be
// backing up the same cluster and namespaces at that moment.
type RestoreValidator interface {
	// ValidatePath validates a restore from an explicit backup path. On top of the common checks
	// it requires the backups to hold data and to be taken at the same time.
	// A path without backup metadata is allowed and restored as is.
	ValidatePath(
		ctx context.Context,
		request *model.RestoreRequest,
		infoGetter backup.InfoGetter,
		backups []model.BackupDetails,
	) error
	// ValidateTimestamp validates point-in-time restore preconditions over the backups the
	// restore would apply.
	ValidateTimestamp(
		ctx context.Context,
		request *model.RestoreTimestampRequest,
		infoGetter backup.InfoGetter,
		backups []model.BackupDetails,
	) error
}

// routineProvider supplies the configured backup routines. It is the part of *model.Config the
// validator reads.
type routineProvider interface {
	Routines() map[string]*model.BackupRoutine
}

type restoreValidator struct {
	startController service.StartController
	routines        routineProvider
}

var _ RestoreValidator = (*restoreValidator)(nil)

// NewRestoreValidator returns a RestoreValidator.
func NewRestoreValidator(
	startController service.StartController,
	routines routineProvider,
) RestoreValidator {
	return &restoreValidator{
		startController: startController,
		routines:        routines,
	}
}

// ValidatePath validates path-restore preconditions. A path without backup metadata has
// nothing to validate and is restored as is.
func (r *restoreValidator) ValidatePath(
	ctx context.Context,
	request *model.RestoreRequest,
	infoGetter backup.InfoGetter,
	backups []model.BackupDetails,
) error {
	if len(backups) == 0 {
		return nil // no backup metadata found; nothing to validate, will try to restore as-is.
	}

	return slices.Concat(
		checks{hasData{backups}, sameSnapshot{backups}, decryptable{backups, request.Policy.EncryptionPolicy}},
		r.namespaceChecks(request.DestinationCluster, request.Policy.Namespace,
			sourceNamespacesFromBackups(backups), infoGetter),
	).firstFailure(ctx)
}

// ValidateTimestamp validates point-in-time restore preconditions.
func (r *restoreValidator) ValidateTimestamp(
	ctx context.Context,
	request *model.RestoreTimestampRequest,
	infoGetter backup.InfoGetter,
	backups []model.BackupDetails,
) error {
	return slices.Concat(
		checks{decryptable{backups, request.Policy.EncryptionPolicy}},
		r.namespaceChecks(request.DestinationCluster, request.Policy.Namespace,
			sourceNamespacesFromBackups(backups), infoGetter),
	).firstFailure(ctx)
}

// namespaceChecks returns the checks of a restore's namespace scope: a configured remap must
// apply to exactly its source namespace, the destination namespaces must exist on the
// destination cluster, and none may conflict with a running backup. The cluster is asked for
// its namespaces only after the remap check passes.
func (r *restoreValidator) namespaceChecks(
	cluster model.AerospikeCluster,
	remapping *model.RestoreNamespace,
	sourceNamespaces []string,
	infoGetter backup.InfoGetter,
) checks {
	destinations := destinationNamespacesForRestore(remapping, sourceNamespaces)

	return checks{
		remapScope{remapping, sourceNamespaces},
		namespacesExist{infoGetter, destinations},
		noBackupConflict{cluster, destinations, r.runningRoutines},
	}
}

// restoreCheck is one precondition of a restore.
type restoreCheck interface {
	check(ctx context.Context) error
}

// checks run in order until one fails.
type checks []restoreCheck

// firstFailure returns the error of the first failing check, marked as a failed prerequisite.
func (c checks) firstFailure(ctx context.Context) error {
	for _, chk := range c {
		if err := chk.check(ctx); err != nil {
			return fmt.Errorf("%w: %w", service.ErrRestorePrerequisitesFailed, err)
		}
	}

	return nil
}

// hasData requires at least one of the backups to hold files.
type hasData struct{ backups []model.BackupDetails }

func (h hasData) check(context.Context) error {
	if allBackupsEmpty(h.backups) {
		return errors.New("backup metadata indicates there is no data to restore (file count is zero)")
	}

	return nil
}

// sameSnapshot requires the backups to be taken at the same time.
type sameSnapshot struct{ backups []model.BackupDetails }

func (s sameSnapshot) check(context.Context) error {
	return validateBackupsCreatedAtTheSameTime(s.backups)
}

// decryptable requires the policy to decrypt every backup.
type decryptable struct {
	backups []model.BackupDetails
	policy  *model.EncryptionPolicy
}

func (d decryptable) check(context.Context) error {
	return validateBackupsEncryption(d.backups, d.policy)
}

// remapScope requires a configured remap to cover exactly the restored namespace.
type remapScope struct {
	remapping        *model.RestoreNamespace
	sourceNamespaces []string
}

func (s remapScope) check(context.Context) error {
	return validateNamespaceRemapScope(s.remapping, s.sourceNamespaces)
}

// namespacesExist requires the destination cluster to have every destination namespace.
type namespacesExist struct {
	infoGetter   backup.InfoGetter
	destinations []string
}

func (n namespacesExist) check(ctx context.Context) error {
	clusterNamespaces, err := n.infoGetter.GetNamespacesList(ctx)
	if err != nil {
		return fmt.Errorf("failed to get namespaces from destination cluster: %w", err)
	}

	return validateNamespacesExist(n.destinations, clusterNamespaces)
}

// noBackupConflict requires no running backup to read what the restore writes. It asks for
// the running routines only when it runs, the last of the checks.
type noBackupConflict struct {
	cluster      model.AerospikeCluster
	destinations []string
	running      func() []*model.BackupRoutine
}

func (n noBackupConflict) check(context.Context) error {
	return validateNoRunningBackupConflict(n.cluster, n.destinations, n.running())
}

// runningRoutines fetches every backup routine that currently has a backup in flight, so a
// restore's namespace conflicts can be decided without going back to the registry per routine.
func (r *restoreValidator) runningRoutines() []*model.BackupRoutine {
	routines := r.routines.Routines()
	running := make([]*model.BackupRoutine, 0, len(routines))
	for _, routine := range routines {
		if r.startController.HasBackupRunning(routine) {
			running = append(running, routine)
		}
	}

	return running
}

// validateNoRunningBackupConflict reports an error when a running backup already occupies the
// cluster the restore writes to and one of its destination namespaces.
func validateNoRunningBackupConflict(
	cluster model.AerospikeCluster,
	destinationNamespaces []string,
	running []*model.BackupRoutine,
) error {
	clusterHash := cluster.Hash()
	for _, routine := range running {
		// Only block if the running backup reads from the cluster the restore writes to.
		if routine.SourceCluster.Hash() != clusterHash {
			continue
		}

		if scope, ok := routine.Scope.Overlap(destinationNamespaces); ok {
			return errRestoreConflictsWithBackup(routine.Name, cluster, scope)
		}
	}

	return nil
}

// errRestoreConflictsWithBackup describes a restore blocked by a backup running on the same
// cluster; scope names what they collide on.
func errRestoreConflictsWithBackup(routineName string, cluster model.AerospikeCluster, scope string) error {
	return fmt.Errorf("restore not allowed during backups on routine %s (cluster %s, %s). "+
		"Please cancel existing backups jobs to perform restore", routineName, cluster.Label(), scope)
}

// validateNamespacesExist reports an error naming the first destination namespace that does not
// exist on the destination cluster. destinationNamespaces is guaranteed non-empty: every restore
// resolves at least one source namespace, and every source namespace maps to a destination
// namespace before this runs (see destinationNamespacesForRestore).
func validateNamespacesExist(destinationNamespaces, clusterNamespaces []string) error {
	for _, ns := range destinationNamespaces {
		if !slices.Contains(clusterNamespaces, ns) {
			return fmt.Errorf("destination cluster does not have required namespace: %s", ns)
		}
	}

	return nil
}

// validateBackupsCreatedAtTheSameTime ensures all selected backups belong to the same snapshot.
func validateBackupsCreatedAtTheSameTime(backups []model.BackupDetails) error {
	for i, b := range backups {
		if !b.Created.Equal(backups[0].Created) {
			return fmt.Errorf("backup at index %d created at %s differs from first backup created at %s",
				i, b.Created.String(), backups[0].Created.String())
		}
	}

	return nil
}

// validateBackupsEncryption validates that the backups encryption matches the provided policy.
func validateBackupsEncryption(backups []model.BackupDetails, policy *model.EncryptionPolicy) error {
	for _, b := range backups {
		if err := policy.ValidateCanDecrypt(b.Encryption); err != nil {
			return err
		}
	}

	return nil
}

// validateNamespaceRemapScope ensures a configured namespace remap only applies to a restore
// scoped to exactly its source namespace. A remap is a strict 1:1 rewrite at record level:
// backup-go's changeNamespace processor rejects any record whose namespace differs from
// Source, so a restore that also touches other namespaces would fail record-by-record deep in
// the write pipeline instead of being rejected here with a clear reason.
func validateNamespaceRemapScope(remapping *model.RestoreNamespace, sourceNamespaces []string) error {
	if remapping == nil {
		return nil
	}

	if len(sourceNamespaces) == 0 || !allNamespacesEqual(sourceNamespaces, remapping.Source) {
		return fmt.Errorf(
			"namespace remap from %q requires the restore to be scoped to exactly that namespace, got %v",
			remapping.Source, sourceNamespaces)
	}

	return nil
}

// destinationNamespacesForRestore resolves the destination namespaces a restore writes to:
// each source namespace mapped through the policy's remapping, if any. A nil remapping is safe;
// RestoreNamespace.DestinationOr is nil-receiver safe and returns the source namespace unchanged.
func destinationNamespacesForRestore(remapping *model.RestoreNamespace, sourceNamespaces []string) []string {
	destinations := make([]string, len(sourceNamespaces))
	for i, ns := range sourceNamespaces {
		destinations[i] = remapping.DestinationOr(ns)
	}

	return destinations
}

// sourceNamespacesFromBackups extracts unique source namespaces from backup metadata entries.
func sourceNamespacesFromBackups(backups []model.BackupDetails) []string {
	namespaces := make([]string, 0, len(backups))
	for _, b := range backups {
		namespaces = append(namespaces, b.Namespace)
	}

	return coll.Unique(namespaces)
}

// allNamespacesEqual reports whether every namespace in the list equals target.
func allNamespacesEqual(namespaces []string, target string) bool {
	for _, ns := range namespaces {
		if ns != target {
			return false
		}
	}

	return true
}

func allBackupsEmpty(backups []model.BackupDetails) bool {
	for _, b := range backups {
		if !isEmpty(b) { // found one not empty backup
			return false
		}
	}

	return true
}

// isEmpty reports whether a scan backup has no files, and so no data.
func isEmpty(b model.BackupDetails) bool {
	return b.FileCount == 0
}
