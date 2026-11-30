package serverbackup

import (
	"testing"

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
				"by path": validator.ValidatePath(t.Context(), &model.RestoreRequest{Policy: policy}, nil, tt.backups),
				"by timestamp": validator.ValidateTimestamp(t.Context(),
					&model.RestoreTimestampRequest{Policy: policy}, nil, tt.backups),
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
