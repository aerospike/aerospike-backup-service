package service

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// backupAt returns a backup of the namespace created at the given time, in milliseconds. A zero
// from makes it a full backup.
func backupAt(namespace string, created, from int64) model.BackupDetails {
	metadata := model.BackupMetadata{Namespace: namespace, Created: time.UnixMilli(created)}
	if from != 0 {
		metadata.From = time.UnixMilli(from)
	}

	return model.BackupDetails{BackupMetadata: metadata}
}

// TestFindRestoreChains checks that every namespace gets its own latest full backup and only
// the incremental backups after it, though the incremental backups are read once, from the
// earliest of the chosen full backups.
func TestFindRestoreChains(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	request := &model.RestoreTimestampRequest{RoutineName: "routine", Time: time.UnixMilli(5000)}

	oldFull1 := backupAt("ns1", 1000, 0)
	full1 := backupAt("ns1", 3000, 0)
	full2 := backupAt("ns2", 1000, 0)
	staleIncr1 := backupAt("ns1", 2000, 1000) // older than the full backup ns1 restores from
	incr1 := backupAt("ns1", 4000, 3000)
	incr2a := backupAt("ns2", 2000, 1000)
	incr2b := backupAt("ns2", 4000, 2000)

	reader := NewMockBackupReader(ctrl)
	gomock.InOrder(
		reader.EXPECT().GetBackups(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, filter BackupFilter) ([]model.BackupDetails, error) {
				routineFilter, ok := filter.(*RoutineFilter)
				require.True(t, ok)
				assert.Equal(t, model.BackupTypeFull, routineFilter.BackupType())
				assert.Equal(t, "routine", routineFilter.RoutineName())
				assert.Equal(t, request.Time, *routineFilter.ToTime)

				return []model.BackupDetails{oldFull1, full2, full1}, nil
			}),
		reader.EXPECT().GetBackups(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, filter BackupFilter) ([]model.BackupDetails, error) {
				routineFilter, ok := filter.(*RoutineFilter)
				require.True(t, ok)
				assert.Equal(t, model.BackupTypeIncremental, routineFilter.BackupType())
				assert.Equal(t, full2.Created, *routineFilter.FromTime, "the earliest chosen full backup")
				assert.Equal(t, request.Time, *routineFilter.ToTime)

				return []model.BackupDetails{staleIncr1, incr2a, incr1, incr2b}, nil
			}),
	)

	chains, err := FindRestoreChains(t.Context(), reader, request)

	require.NoError(t, err)
	assert.Equal(t, map[string]RestoreChain{
		"ns1": {Full: full1, Incrementals: []model.BackupDetails{incr1}},
		"ns2": {Full: full2, Incrementals: []model.BackupDetails{incr2a, incr2b}},
	}, chains)
	assert.ElementsMatch(t, []model.BackupDetails{full1, incr1, full2, incr2a, incr2b}, AllBackups(chains))
}

// TestRestoreChains checks that backups created after the time are left out, and that every
// namespace gets its own latest full backup and only the incremental backups after it.
func TestRestoreChains(t *testing.T) {
	t.Parallel()

	oldFull1 := backupAt("ns1", 1000, 0)
	full1 := backupAt("ns1", 3000, 0)
	full2 := backupAt("ns2", 1000, 0)
	staleIncr1 := backupAt("ns1", 2000, 1000) // older than the full backup ns1 restores from
	incr1 := backupAt("ns1", 4000, 3000)
	incr2 := backupAt("ns2", 4000, 1000)
	laterFull2 := backupAt("ns2", 6000, 0)
	laterIncr1 := backupAt("ns1", 6000, 4000)

	chains, err := RestoreChains([]model.BackupDetails{
		oldFull1, full1, full2, staleIncr1, incr1, incr2, laterFull2, laterIncr1,
	}, time.UnixMilli(5000))

	require.NoError(t, err)
	assert.Equal(t, map[string]RestoreChain{
		"ns1": {Full: full1, Incrementals: []model.BackupDetails{incr1}},
		"ns2": {Full: full2, Incrementals: []model.BackupDetails{incr2}},
	}, chains)
}

func TestRestoreChains_NoFullBackup(t *testing.T) {
	t.Parallel()

	chains, err := RestoreChains([]model.BackupDetails{
		backupAt("ns1", 2000, 1000),
		backupAt("ns1", 6000, 0),
	}, time.UnixMilli(5000))

	require.EqualError(t, err, "no full backups found")
	assert.Nil(t, chains)
}

func TestLogSkippedNamespaces(t *testing.T) {
	t.Parallel()

	backups := []model.BackupDetails{backupAt("ns1", 1000, 0), backupAt("ns2", 2000, 1000)}
	chains, err := RestoreChains(backups, time.UnixMilli(5000))
	require.NoError(t, err)

	var logs bytes.Buffer
	LogSkippedNamespaces(backups, chains, slog.New(slog.NewTextHandler(&logs, nil)))

	assert.Contains(t, logs.String(), "namespace=ns2")
	assert.NotContains(t, logs.String(), "namespace=ns1")
}

func TestFindRestoreChains_Fails(t *testing.T) {
	t.Parallel()

	readErr := errors.New("storage is down")
	full := []model.BackupDetails{backupAt("ns1", 1000, 0)}

	tests := []struct {
		name            string
		fullBackups     []model.BackupDetails
		fullErr         error
		incrementalsErr error
		wantErr         string
	}{
		{name: "no full backups", wantErr: "no full backups found"},
		{name: "full backups unreadable", fullErr: readErr, wantErr: "failed to read full backups: storage is down"},
		{
			name:            "incremental backups unreadable",
			fullBackups:     full,
			incrementalsErr: readErr,
			wantErr:         "failed to find incremental backups: storage is down",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			reader := NewMockBackupReader(ctrl)
			reader.EXPECT().GetBackups(gomock.Any(), gomock.Any()).Return(tt.fullBackups, tt.fullErr)
			reader.EXPECT().GetBackups(gomock.Any(), gomock.Any()).Return(nil, tt.incrementalsErr).MaxTimes(1)

			_, err := FindRestoreChains(t.Context(), reader, &model.RestoreTimestampRequest{RoutineName: "routine"})

			require.EqualError(t, err, tt.wantErr)
		})
	}
}

// A chain of differential backups keeps every incremental backup, a chain of cumulative ones
// keeps only the newest, and an incremental backup that is not newer than the full backup is
// dropped.
func TestFilterIncrementals(t *testing.T) {
	t.Parallel()

	full := backupAt("ns", 1000, 0)

	tests := []struct {
		name         string
		incrementals []model.BackupDetails
		wantCreated  []int64
	}{
		{
			name: "differential",
			incrementals: []model.BackupDetails{
				backupAt("ns", 3000, 2000), backupAt("ns", 2000, 1000), backupAt("ns", 900, 500),
			},
			wantCreated: []int64{2000, 3000},
		},
		{
			name:         "cumulative",
			incrementals: []model.BackupDetails{backupAt("ns", 3000, 1000), backupAt("ns", 2000, 1000)},
			wantCreated:  []int64{3000},
		},
		{
			name:         "created with the full backup",
			incrementals: []model.BackupDetails{backupAt("ns", 1000, 500)},
			wantCreated:  []int64{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			created := make([]int64, 0, len(tt.incrementals))
			for _, incremental := range filterIncrementals(full, tt.incrementals) {
				created = append(created, incremental.Created.UnixMilli())
			}

			assert.Equal(t, tt.wantCreated, created)
		})
	}
}

// finishedAt returns the backup with its consistency and the time it finished, in milliseconds.
func finishedAt(
	backup model.BackupDetails, consistency model.BackupConsistency, finished int64,
) model.BackupDetails {
	backup.Consistency = consistency
	backup.Finished = time.UnixMilli(finished)

	return backup
}

// An incremental backup that started after a strict full backup and ended by the time the full one
// did is dropped, and it does not cover an older one that ended later.
func TestFilterIncrementals_EndedWithinFull(t *testing.T) {
	t.Parallel()

	const (
		strict = model.BackupConsistencyStrict
		scan   = model.BackupConsistency("")
	)

	tests := []struct {
		name         string
		full         model.BackupDetails
		incrementals []model.BackupDetails
		wantCreated  []int64
	}{
		{
			name:         "ended after the strict full",
			full:         finishedAt(backupAt("ns", 1000, 0), strict, 5000),
			incrementals: []model.BackupDetails{finishedAt(backupAt("ns", 2000, 500), strict, 5001)},
			wantCreated:  []int64{2000},
		},
		{
			name:         "ended before the strict full",
			full:         finishedAt(backupAt("ns", 1000, 0), strict, 5000),
			incrementals: []model.BackupDetails{finishedAt(backupAt("ns", 2000, 500), strict, 4999)},
			wantCreated:  []int64{},
		},
		{
			name:         "ended with the strict full",
			full:         finishedAt(backupAt("ns", 1000, 0), strict, 5000),
			incrementals: []model.BackupDetails{finishedAt(backupAt("ns", 2000, 500), strict, 5000)},
			wantCreated:  []int64{},
		},
		{
			name:         "ended before the scan full",
			full:         finishedAt(backupAt("ns", 1000, 0), scan, 5000),
			incrementals: []model.BackupDetails{finishedAt(backupAt("ns", 2000, 500), scan, 4999)},
			wantCreated:  []int64{2000},
		},
		{
			name:         "ended before the fuzzy full",
			full:         finishedAt(backupAt("ns", 1000, 0), model.BackupConsistencyFuzzy, 5000),
			incrementals: []model.BackupDetails{finishedAt(backupAt("ns", 2000, 500), strict, 4999)},
			wantCreated:  []int64{2000},
		},
		{
			name:         "no finish time",
			full:         finishedAt(backupAt("ns", 1000, 0), strict, 5000),
			incrementals: []model.BackupDetails{backupAt("ns", 2000, 500)},
			wantCreated:  []int64{2000},
		},
		{
			name: "a dropped one covers no older one",
			full: finishedAt(backupAt("ns", 1000, 0), strict, 5000),
			incrementals: []model.BackupDetails{
				finishedAt(backupAt("ns", 2000, 500), strict, 6000),
				finishedAt(backupAt("ns", 3000, 500), strict, 4999),
			},
			wantCreated: []int64{2000},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			created := make([]int64, 0, len(tt.incrementals))
			for _, incremental := range filterIncrementals(tt.full, tt.incrementals) {
				created = append(created, incremental.Created.UnixMilli())
			}

			assert.Equal(t, tt.wantCreated, created)
		})
	}
}
