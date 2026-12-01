package serverbackup

import (
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/require"
)

func TestRestoreValidator(t *testing.T) {
	t.Parallel()

	strict := model.BackupDetails{Key: "routine/261028T120000-strc"}
	recordedStrict := model.BackupDetails{
		Key:            "routine/261028T120500-strr",
		BackupMetadata: model.BackupMetadata{Consistency: model.BackupConsistencyStrict},
	}
	fuzzy := model.BackupDetails{
		Key:            "routine/261028T121000-fuzz",
		BackupMetadata: model.BackupMetadata{Consistency: model.BackupConsistencyFuzzy},
	}

	tests := []struct {
		name    string
		mode    model.RestoreMode
		backups []model.BackupDetails
		wantErr string
	}{
		{
			name:    "strict restore of strict backups",
			mode:    model.RestoreModeStrict,
			backups: []model.BackupDetails{strict, recordedStrict},
		},
		{name: "fuzzy restore of a fuzzy backup", mode: model.RestoreModeFuzzy, backups: []model.BackupDetails{fuzzy}},
		{
			name:    "strict restore of a fuzzy backup",
			mode:    model.RestoreModeStrict,
			backups: []model.BackupDetails{strict, fuzzy},
			wantErr: `backup routine/261028T121000-fuzz is fuzzy, and mode "strict" restores strict backups only; ` +
				`restore it by path in mode "fuzzy"`,
		},
		{
			// A consistency this version does not know is not strict, as the server treats it.
			name: "strict restore of a backup of unknown consistency",
			mode: model.RestoreModeStrict,
			backups: []model.BackupDetails{{
				Key:            "routine/261028T122000-unkn",
				BackupMetadata: model.BackupMetadata{Consistency: "eventual"},
			}},
			wantErr: `backup routine/261028T122000-unkn is eventual, and mode "strict" restores strict backups ` +
				`only; restore it by path in mode "fuzzy"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			validator := NewRestoreValidator()
			policy := model.RestorePolicy{Mode: tt.mode}

			errs := map[string]error{
				"by path":      validator.ValidatePath(&model.RestoreRequest{Policy: policy}, tt.backups),
				"by timestamp": validator.ValidateTimestamp(&model.RestoreTimestampRequest{Policy: policy}, tt.backups),
			}

			for name, err := range errs {
				if tt.wantErr == "" {
					require.NoError(t, err, name)
					continue
				}
				require.EqualError(t, err, tt.wantErr, name)
			}
		})
	}
}

// TestRestoreValidator_IncrementalByPath checks that a strict restore by path of an incremental
// backup is refused, while a fuzzy one, and a strict restore by timestamp of a chain that holds
// it, pass.
func TestRestoreValidator_IncrementalByPath(t *testing.T) {
	t.Parallel()

	full := model.BackupDetails{Key: "routine/261028T120000-full"}
	incremental := model.BackupDetails{
		Key:            "routine/261028T121000-incr",
		BackupMetadata: model.BackupMetadata{From: time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)},
	}
	validator := NewRestoreValidator()
	strict := model.RestorePolicy{Mode: model.RestoreModeStrict}
	fuzzy := model.RestorePolicy{Mode: model.RestoreModeFuzzy}

	require.NoError(t, validator.ValidatePath(&model.RestoreRequest{Policy: strict}, []model.BackupDetails{full}))
	require.NoError(t, validator.ValidatePath(&model.RestoreRequest{Policy: fuzzy}, []model.BackupDetails{incremental}))
	require.NoError(t, validator.ValidateTimestamp(
		&model.RestoreTimestampRequest{Policy: strict}, []model.BackupDetails{full, incremental}))

	err := validator.ValidatePath(&model.RestoreRequest{Policy: strict}, []model.BackupDetails{incremental})

	require.EqualError(t, err, `backup routine/261028T121000-incr is incremental, and mode "strict" would clear the `+
		`namespace and load its changes only; restore by timestamp, or restore it in mode "fuzzy"`)
}
