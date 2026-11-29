package service

import (
	"log/slog"
	"sync"
)

// ReadLockBackups read-locks backupReads, so that retention deletes no backup meanwhile, and
// returns the unlock. It logs when the caller has to wait for retention to finish.
func ReadLockBackups(backupReads *sync.RWMutex, logger *slog.Logger) func() {
	if !backupReads.TryRLock() {
		logger.Info("Waiting for retention to finish")
		backupReads.RLock()
	}

	return backupReads.RUnlock
}
