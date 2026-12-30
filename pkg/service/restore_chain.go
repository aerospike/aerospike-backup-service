package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// RestoreChain is the backups that restore a namespace to a point in time: its latest full
// backup up to that time and the incremental backups after it, oldest first.
type RestoreChain struct {
	Full         model.BackupDetails
	Incrementals []model.BackupDetails
}

// Backups returns the backups of the chain, the full backup first.
func (c RestoreChain) Backups() []model.BackupDetails {
	return append([]model.BackupDetails{c.Full}, c.Incrementals...)
}

// errNoFullBackups is returned when no namespace has a full backup to restore from.
var errNoFullBackups = errors.New("no full backups found")

// FindRestoreChains returns the restore chains of the request's routine, as RestoreChains does,
// from the backups reader lists. It reads the incremental backups once, from the earliest of the
// namespaces' latest full backups, so that it reads none older than every chain.
func FindRestoreChains(
	ctx context.Context, reader BackupReader, request *model.RestoreTimestampRequest,
) (map[string]RestoreChain, error) {
	fullBackups, err := reader.GetBackups(ctx,
		newRoutineBackupFilter(request.RoutineName, request.Storage, model.BackupTypeFull).
			WithToTime(request.Time),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to read full backups: %w", err)
	}

	if len(fullBackups) == 0 {
		return nil, errNoFullBackups
	}

	latestFullByNamespace := latestBackupsByNamespace(fullBackups)
	incrementalBackups, err := reader.GetBackups(ctx,
		newRoutineBackupFilter(request.RoutineName, request.Storage, model.BackupTypeIncremental).
			WithFromTime(earliestSelectedFullBackup(latestFullByNamespace).Created).
			WithToTime(request.Time))
	if err != nil {
		return nil, fmt.Errorf("failed to find incremental backups: %w", err)
	}

	return buildRestoreChainsByNamespace(latestFullByNamespace, splitByNamespace(incrementalBackups)), nil
}

// RestoreChains returns the chain of each namespace that restores it to time t, keyed by
// namespace, from a routine's backups. A namespace with no full backup up to t has no chain, and
// it is an error when no namespace has one.
func RestoreChains(backups []model.BackupDetails, t time.Time) (map[string]RestoreChain, error) {
	var fullBackups, incrementalBackups []model.BackupDetails
	for _, backup := range backups {
		if backup.Created.After(t) {
			continue
		}

		if backup.BackupType() == model.BackupTypeFull {
			fullBackups = append(fullBackups, backup)
		} else {
			incrementalBackups = append(incrementalBackups, backup)
		}
	}

	if len(fullBackups) == 0 {
		return nil, errNoFullBackups
	}

	return buildRestoreChainsByNamespace(latestBackupsByNamespace(fullBackups), splitByNamespace(incrementalBackups)), nil
}

// latestBackupsByNamespace picks the newest backup per namespace from the provided list.
func latestBackupsByNamespace(backups []model.BackupDetails) map[string]model.BackupDetails {
	latestByNamespace := make(map[string]model.BackupDetails, len(backups))
	for _, b := range backups {
		current, exists := latestByNamespace[b.Namespace]
		if !exists || current.Created.Before(b.Created) {
			latestByNamespace[b.Namespace] = b
		}
	}

	return latestByNamespace
}

// earliestSelectedFullBackup returns the oldest backup from selected per-namespace full backups.
func earliestSelectedFullBackup(selectedFullByNamespace map[string]model.BackupDetails) model.BackupDetails {
	backups := slices.Collect(maps.Values(selectedFullByNamespace))
	return slices.MinFunc(backups, func(a, b model.BackupDetails) int {
		return a.Created.Compare(b.Created)
	})
}

// buildRestoreChainsByNamespace constructs the restore chain of each namespace: its selected
// full backup and the eligible incrementals after it, in chronological order.
func buildRestoreChainsByNamespace(
	latestFullByNamespace map[string]model.BackupDetails,
	incrementalsByNamespace map[string][]model.BackupDetails,
) map[string]RestoreChain {
	chains := make(map[string]RestoreChain, len(latestFullByNamespace))
	for ns, full := range latestFullByNamespace {
		chains[ns] = RestoreChain{
			Full:         full,
			Incrementals: filterIncrementals(full, incrementalsByNamespace[ns]),
		}
	}

	return chains
}

// AllBackups returns the backups of every chain.
func AllBackups(chains map[string]RestoreChain) []model.BackupDetails {
	var backups []model.BackupDetails
	for _, chain := range chains {
		backups = append(backups, chain.Backups()...)
	}

	return backups
}

// filterIncrementals returns the incremental backups to apply after full, oldest first: those
// newer than full, but for any that newer ones cover, since a backup holds every change from its From.
// Those that hold nothing full lacks are left out too.
func filterIncrementals(
	full model.BackupDetails, incrementals []model.BackupDetails,
) []model.BackupDetails {
	slices.SortFunc(incrementals, func(a, b model.BackupDetails) int {
		return b.Created.Compare(a.Created)
	})

	filteredIncr := make([]model.BackupDetails, 0, len(incrementals))
	var coveredUntil time.Time

	for _, incr := range incrementals {
		if !incr.Created.After(full.Created) {
			continue
		}

		if endsWithin(full, incr) {
			continue
		}

		if !coveredUntil.IsZero() && !incr.From.Before(coveredUntil) {
			continue
		}

		filteredIncr = append(filteredIncr, incr)
		if !incr.From.IsZero() {
			coveredUntil = incr.From
		}
	}

	slices.Reverse(filteredIncr)

	return filteredIncr
}

// endsWithin reports whether incr holds no change that full lacks: a strict full holds every change
// up to its Finished, and incr ended by then. The server refuses such a backup after full. One
// with no finish time is kept, for the server to judge.
func endsWithin(full, incr model.BackupDetails) bool {
	return full.Consistency == model.BackupConsistencyStrict &&
		!incr.Finished.IsZero() && !incr.Finished.After(full.Finished)
}

func splitByNamespace(backups []model.BackupDetails) map[string][]model.BackupDetails {
	backupsByNamespace := make(map[string][]model.BackupDetails)
	for _, b := range backups {
		backupsByNamespace[b.Namespace] = append(backupsByNamespace[b.Namespace], b)
	}

	return backupsByNamespace
}

// LogSkippedNamespaces warns about every namespace that has backups but no chain, so a restore
// that leaves a namespace out says so.
func LogSkippedNamespaces(backups []model.BackupDetails, chains map[string]RestoreChain, logger *slog.Logger) {
	for ns := range splitByNamespace(backups) {
		if _, restored := chains[ns]; !restored {
			logger.Warn("Namespace is not restored: it has no full backup up to the restore time",
				slog.String("namespace", ns))
		}
	}
}

// LogChainGaps warns about every gap between a full backup and the incremental backups after it.
func LogChainGaps(chains map[string]RestoreChain, logger *slog.Logger) {
	for ns, chain := range chains {
		backups := chain.Backups()

		for i := 0; i < len(backups)-1; i++ {
			prev := backups[i]
			next := backups[i+1]

			if prev.Created.Before(next.From) {
				msg := "Gap detected in incremental backup chain"
				if i == 0 {
					msg = "Gap detected between full backup and first incremental"
				}

				logger.Warn(msg,
					slog.Time("gapStart", prev.Created),
					slog.Time("gapEnd", next.From),
					slog.String("namespace", ns))
			}
		}
	}
}
