package service

import (
	"errors"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

var (
	errFullAlreadyRunning          = errors.New("full backup already in progress")
	errIncrementalNoFullBackup     = errors.New("initial full backup not yet completed")
	errIncrementalFullRunning      = errors.New("full backup in progress")
	errIncrementalAlreadyRunning   = errors.New("incremental backup already in progress")
	errIncrementalFullScheduledNow = errors.New("full backup scheduled at same time")
)

// StartDecider decides whether a backup is allowed to start for a given routine.
//
// Implementations should be pure business logic over StartFacts and routine policy,
// with no mutation, locking, or I/O side effects.
type StartDecider interface {
	// CanStart evaluates admission rules for one start attempt.
	//
	// Returns nil when the start is allowed; otherwise returns a descriptive error
	// that explains why admission must be denied.
	CanStart(
		backupType model.BackupType,
		policy *model.BackupPolicy,
		facts StartFacts,
	) error
}

// startDecider is the single entry point that determines whether a backup can be executed right now.
type startDecider struct{}

var _ StartDecider = (*startDecider)(nil)

// StartFacts is the admission-time snapshot consumed by StartDecider.CanStart.
//
// The controller builds this snapshot from registry state plus in-memory pending
// reservations so decision logic can remain deterministic and side-effect free.
type StartFacts struct {
	// FullRunningNow reports whether a full backup is currently running or pending start.
	FullRunningNow bool
	// IncrementalRunningNow reports whether an incremental backup is running or pending start.
	IncrementalRunningNow bool
	// HasCompletedFull reports whether at least one full backup completed in history.
	HasCompletedFull bool
	// FullScheduledNow reports whether this tick is a full-backup cron fire time.
	FullScheduledNow bool
}

// NewStartDecider returns a StartDecider.
func NewStartDecider() StartDecider {
	return &startDecider{}
}

// CanStart applies the admission of the backup type. A type other than full is admitted as
// incremental.
func (g *startDecider) CanStart(
	backupType model.BackupType,
	policy *model.BackupPolicy,
	facts StartFacts,
) error {
	if backupType == model.BackupTypeFull {
		return fullAdmission.verdict(policy, facts)
	}

	return incrementalAdmission.verdict(policy, facts)
}

// fullAdmission refuses a full backup while another one runs.
var fullAdmission = admission{
	{holds: func(policy *model.BackupPolicy, facts StartFacts) bool {
		return facts.FullRunningNow && !allowConcurrentFull(policy)
	}, err: errFullAlreadyRunning},
}

// incrementalAdmission refuses an incremental backup without a full one to build on, and,
// unless the policy allows concurrent incrementals, while any backup runs or a full one is due.
var incrementalAdmission = admission{
	{holds: func(_ *model.BackupPolicy, facts StartFacts) bool { return !facts.HasCompletedFull },
		err: errIncrementalNoFullBackup},
	{holds: exclusive(func(f StartFacts) bool { return f.IncrementalRunningNow }), err: errIncrementalAlreadyRunning},
	{holds: exclusive(func(f StartFacts) bool { return f.FullRunningNow }), err: errIncrementalFullRunning},
	{holds: exclusive(func(f StartFacts) bool { return f.FullScheduledNow }), err: errIncrementalFullScheduledNow},
}

// denial refuses a start with err when holds reports true.
type denial struct {
	holds func(policy *model.BackupPolicy, facts StartFacts) bool
	err   error
}

// admission is the ordered list of denials of a backup type: the first that holds wins.
type admission []denial

// verdict returns the error of the first denial that holds, or nil when the start is allowed.
func (a admission) verdict(policy *model.BackupPolicy, facts StartFacts) error {
	for _, d := range a {
		if d.holds(policy, facts) {
			return d.err
		}
	}

	return nil
}

// exclusive holds when the fact holds and the policy does not allow concurrent incrementals.
func exclusive(fact func(StartFacts) bool) func(*model.BackupPolicy, StartFacts) bool {
	return func(policy *model.BackupPolicy, facts StartFacts) bool {
		return fact(facts) && !policy.AllowConcurrentIncremental()
	}
}

func allowConcurrentFull(_ *model.BackupPolicy) bool {
	// Future extension point for BackupPolicy.AllowConcurrentFull.
	return false
}
