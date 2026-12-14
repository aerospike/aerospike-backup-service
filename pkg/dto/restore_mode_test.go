package dto

import (
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRestoreMode_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		mode    RestoreMode
		want    model.RestoreMode
		wantErr bool
	}{
		{name: "strict", mode: "strict", want: model.RestoreModeStrict},
		{name: "fuzzy in any case", mode: "FUZZY", want: model.RestoreModeFuzzy},
		{name: "unset", mode: ""},
		{name: "unknown", mode: "cold", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := (&BaseRestorePolicy{Mode: tt.mode}).Validate()
			if tt.wantErr {
				require.ErrorIs(t, err, errInvalidValue)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, tt.mode.ToModel())
		})
	}
}

func TestValidateRestorePolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		backupMode model.BackupMode
		policy     model.RestorePolicy
		wantErr    string
	}{
		{name: "server mode with a mode", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeFuzzy}},
		{name: "server mode with options it supports", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{
				Mode:              model.RestoreModeStrict,
				Replace:           new(false),
				EncryptionPolicy:  &model.EncryptionPolicy{Mode: model.EncryptionModeNone},
				CompressionPolicy: &model.CompressionPolicy{Mode: model.CompressionModeNone},
			}},
		{name: "scan mode without a mode", backupMode: model.BackupModeScan},
		{name: "scan mode with options the server lacks", backupMode: model.BackupModeScan,
			policy: model.RestorePolicy{Replace: new(true), Bandwidth: new(int64(1))}},
		{name: "default mode without a mode"},
		{name: "server mode without a mode", backupMode: model.BackupModeServer, wantErr: `"mode" required`},
		{name: "scan mode with a mode", backupMode: model.BackupModeScan,
			policy:  model.RestorePolicy{Mode: model.RestoreModeStrict},
			wantErr: `restore policy sets mode, which only backup-mode "server" supports`},
		{name: "server mode with options it lacks", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{
				Mode:               model.RestoreModeStrict,
				BinList:            []string{"bin"},
				Replace:            new(true),
				Unique:             new(true),
				NoGeneration:       new(true),
				Bandwidth:          new(int64(1)),
				EncryptionPolicy:   &model.EncryptionPolicy{Mode: model.EncryptionModeAES128},
				CompressionPolicy:  &model.CompressionPolicy{Mode: model.CompressionModeZSTD},
				Namespace:          &model.RestoreNamespace{Source: "bar", Destination: "bar"},
				NoRecords:          new(true),
				DisableBatchWrites: new(true),
				BatchSize:          new(1),
				MaxAsyncBatches:    new(1),
				SocketTimeout:      new(time.Second),
				TotalTimeout:       new(time.Second),
			},
			wantErr: "restore policy sets bin-list, replace, unique, no-generation, bandwidth, encryption, " +
				"compression, namespace, no-records, disable-batch-writes, batch-size, " +
				"max-async-batches, socket-timeout, total-timeout, " +
				`which backup-mode "server" does not support`},
		{name: "server mode strict without indexes and UDFs", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeStrict, NoIndexes: new(true), NoUdfs: new(true)}},
		{name: "server mode strict with a set list", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeStrict, SetList: []string{"setA"}}},
		{name: "server mode fuzzy with a set list", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeFuzzy, SetList: []string{"setA"}}},
		{name: "server mode strict with a filter expression", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeStrict, FilterExpression: "kwOTUQKjYWdlGQ=="}},
		{name: "server mode fuzzy with a filter expression", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeFuzzy, FilterExpression: "kwOTUQKjYWdlGQ=="}},
		{name: "scan mode with a filter expression", backupMode: model.BackupModeScan,
			policy:  model.RestorePolicy{FilterExpression: "kwOTUQKjYWdlGQ=="},
			wantErr: `restore policy sets filter-exp, which only backup-mode "server" supports`},
		{name: "server mode strict with a retry policy", backupMode: model.BackupModeServer,
			policy:  model.RestorePolicy{Mode: model.RestoreModeStrict, RetryPolicy: &model.RetryPolicy{}},
			wantErr: `restore policy sets retry-policy, which mode "strict" does not support`},
		{name: "server mode fuzzy with a retry policy", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeFuzzy, RetryPolicy: &model.RetryPolicy{}}},
		{name: "server mode fuzzy with the write options", backupMode: model.BackupModeServer,
			policy: model.RestorePolicy{Mode: model.RestoreModeFuzzy, MaxInflight: new(10),
				IgnoreRecordError: new(true), ApplyMetadataLast: new(true)}},
		{name: "server mode strict with max-inflight", backupMode: model.BackupModeServer,
			policy:  model.RestorePolicy{Mode: model.RestoreModeStrict, MaxInflight: new(10)},
			wantErr: `restore policy sets max-inflight, which mode "strict" does not support`},
		{name: "server mode strict with ignore-record-error", backupMode: model.BackupModeServer,
			policy:  model.RestorePolicy{Mode: model.RestoreModeStrict, IgnoreRecordError: new(false)},
			wantErr: `restore policy sets ignore-record-error, which mode "strict" does not support`},
		{name: "server mode strict with apply-metadata-last", backupMode: model.BackupModeServer,
			policy:  model.RestorePolicy{Mode: model.RestoreModeStrict, ApplyMetadataLast: new(true)},
			wantErr: `restore policy sets apply-metadata-last, which mode "strict" does not support`},
		{name: "scan mode with the write options", backupMode: model.BackupModeScan,
			policy: model.RestorePolicy{MaxInflight: new(10), IgnoreRecordError: new(true),
				ApplyMetadataLast: new(true)},
			wantErr: `restore policy sets max-inflight, ignore-record-error, apply-metadata-last, ` +
				`which only backup-mode "server" supports`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			config := &model.Config{ServiceConfig: model.ServiceConfig{
				Backup: &model.BackupCommonConfig{BackupMode: tt.backupMode},
			}}

			err := validateRestorePolicy(&tt.policy, config)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
		})
	}
}

func TestValidateRestoreStorage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		backupMode model.BackupMode
		storage    model.Storage
		wantErr    string
	}{
		{name: "server mode S3", backupMode: model.BackupModeServer, storage: &model.S3Storage{}},
		{name: "scan mode S3", backupMode: model.BackupModeScan, storage: &model.S3Storage{}},
		{name: "scan mode local", backupMode: model.BackupModeScan, storage: &model.LocalStorage{}},
		{name: "server mode local", backupMode: model.BackupModeServer, storage: &model.LocalStorage{},
			wantErr: `the restore storage is not S3 storage, which backup-mode "server" requires`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			config := &model.Config{ServiceConfig: model.ServiceConfig{
				Backup: &model.BackupCommonConfig{BackupMode: tt.backupMode},
			}}

			err := validateRestoreStorage(tt.storage, config)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errInvalidValue)
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
		})
	}
}

func TestValidateBackupKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		backupMode model.BackupMode
		key        string
		wantErr    string
	}{
		{name: "server mode routine folder", backupMode: model.BackupModeServer, key: "daily/260316T142035-k3f9"},
		{name: "server mode nested folder", backupMode: model.BackupModeServer,
			key: "exports/q4/260316T142035-k3f9"},
		{name: "server mode storage root", backupMode: model.BackupModeServer, key: "260316T142035-k3f9"},
		{name: "scan mode path", backupMode: model.BackupModeScan, key: "daily/backup/1739538000000/data"},
		{name: "server mode folder only", backupMode: model.BackupModeServer, key: "daily",
			wantErr: "does not end with a server backup job id"},
		{name: "server mode malformed job id", backupMode: model.BackupModeServer, key: "daily/backup",
			wantErr: "does not end with a server backup job id"},
		{name: "server mode path inside a backup", backupMode: model.BackupModeServer,
			key: "daily/260316T142035-k3f9/bar", wantErr: "does not end with a server backup job id"},
		{name: "server mode info separator in folder", backupMode: model.BackupModeServer,
			key: "a;b/260316T142035-k3f9", wantErr: `must not contain ";"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			config := &model.Config{ServiceConfig: model.ServiceConfig{
				Backup: &model.BackupCommonConfig{BackupMode: tt.backupMode},
			}}

			err := validateBackupKey(tt.key, config)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errInvalidValue)
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
		})
	}
}
