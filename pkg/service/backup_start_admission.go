package service

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// ErrBackupSkipped is wrapped by every StartController denial: the backup was not started.
var ErrBackupSkipped = errors.New("backup skipped")

// StartController decides whether a backup may start and holds the reservation until the run ends.
type StartController interface {
	// TryStart asks permission to start a backup of the given type for the routine.
	//
	// If the start is denied, it returns an error wrapping ErrBackupSkipped.
	// If it is allowed, it returns a release callback that MUST be called exactly
	// once to clear the reservation.
	TryStart(
		routine *model.BackupRoutine,
		now time.Time,
		backupType model.BackupType,
	) (release func(), err error)
	// HasBackupRunning reports whether a full or incremental backup is active for the
	// routine, including admitted starts not yet visible in the running-backups registry.
	HasBackupRunning(routine *model.BackupRoutine) bool
}

type startController struct {
	registry     BackupStateRegistry
	startDecider StartDecider

	mu sync.Mutex
	// activeReservations tracks how many pending starts exist by routine+type.
	activeReservations map[reservationKey]int
}

var _ StartController = (*startController)(nil)

type reservationKey struct {
	routineName string
	backupType  model.BackupType
}

// NewStartController returns a StartController.
func NewStartController(
	registry BackupStateRegistry,
	policy StartDecider,
) StartController {
	return &startController{
		registry:           registry,
		startDecider:       policy,
		activeReservations: make(map[reservationKey]int),
	}
}

func (s *startController) TryStart(
	routine *model.BackupRoutine,
	now time.Time,
	backupType model.BackupType,
) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	facts := s.buildStartFacts(routine, now)
	if err := s.startDecider.CanStart(backupType, routine.BackupPolicy, facts); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBackupSkipped, err)
	}

	key := reservationKey{
		routineName: routine.Name,
		backupType:  backupType,
	}
	s.activeReservations[key]++

	return sync.OnceFunc(func() { s.release(key) }), nil
}

// HasBackupRunning reports whether a full or incremental backup is active for the routine.
func (s *startController) HasBackupRunning(routine *model.BackupRoutine) bool {
	if s.registry.GetRoutineState(routine).IsRunning() {
		return true
	}

	return s.hasPendingStart(routine.Name, model.BackupTypeFull) ||
		s.hasPendingStart(routine.Name, model.BackupTypeIncremental)
}

func (s *startController) hasPendingStart(routineName string, backupType model.BackupType) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.hasPendingStartLocked(reservationKey{
		routineName: routineName,
		backupType:  backupType,
	})
}

func (s *startController) hasPendingStartLocked(key reservationKey) bool {
	return s.activeReservations[key] > 0
}

// release clears one reservation for key. TryStart wraps it in sync.OnceFunc, so each
// reservation is released once however often its callback runs.
func (s *startController) release(key reservationKey) {
	s.mu.Lock()
	defer s.mu.Unlock()

	count := s.activeReservations[key]
	if count <= 1 {
		delete(s.activeReservations, key)
		return
	}
	s.activeReservations[key] = count - 1
}

// buildStartFacts composes admission facts.
func (s *startController) buildStartFacts(routine *model.BackupRoutine, now time.Time) StartFacts {
	state := s.registry.GetRoutineState(routine)
	fullRunning := s.hasPendingStartLocked(reservationKey{
		routineName: routine.Name,
		backupType:  model.BackupTypeFull,
	})
	incrRunning := s.hasPendingStartLocked(reservationKey{
		routineName: routine.Name,
		backupType:  model.BackupTypeIncremental,
	})

	return StartFacts{
		// Reservation is treated as running for admission checks.
		FullRunningNow:        fullRunning,
		IncrementalRunningNow: incrRunning,
		// History still comes from registry.
		HasCompletedFull: !state.LastRunTime.NoFullBackup(),
		FullScheduledNow: routine.FullSchedule().IsFireTime(now),
	}
}
