package dto

import (
	"strings"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClusterFromReader(t *testing.T) {
	yamlCluster := `
seed-nodes:
  - host-name: localhost
    port: 3000
`
	cluster, err := NewValidatedFromReader[AerospikeCluster](strings.NewReader(yamlCluster), decoder.YAML)
	require.NoError(t, err)
	require.Len(t, cluster.SeedNodes, 1)
	assert.Equal(t, "localhost", cluster.SeedNodes[0].HostName)
	assert.Equal(t, Port(3000), cluster.SeedNodes[0].Port)
}

func TestBackupPolicyFromReader(t *testing.T) {
	yamlPolicy := `
parallel: 4
`
	policy, err := NewFromReader[BackupPolicy](strings.NewReader(yamlPolicy), decoder.YAML)
	require.NoError(t, err)
	require.NoError(t, policy.Validate())
	require.NotNil(t, policy.Parallel)
	assert.Equal(t, 4, *policy.Parallel)
}

func TestNewRoutineFromReader(t *testing.T) {
	yamlRoutine := `
source-cluster: cluster1
storage: storage1
interval-cron: "@daily"
namespaces: []
`
	routine, err := NewValidatedFromReader[BackupRoutine](strings.NewReader(yamlRoutine), decoder.YAML)
	require.NoError(t, err)
	assert.Equal(t, "cluster1", routine.SourceCluster)
	assert.Equal(t, "storage1", routine.Storage)
	assert.Equal(t, "@daily", routine.IntervalCron)
	require.NotNil(t, routine.Namespaces)
	assert.Empty(t, *routine.Namespaces)
}

func TestNewBackupDetailsFromModel(t *testing.T) {
	created := time.Date(2025, 3, 20, 14, 50, 0, 0, time.UTC)
	finished := created.Add(30 * time.Second)
	from := created.Add(-24 * time.Hour)
	storage := &model.LocalStorage{Path: "/tmp/backups"}
	detailsModel := model.NewBackupDetails(
		model.BackupMetadata{
			Created:             created,
			Finished:            finished,
			From:                from,
			Namespace:           "test-ns",
			RecordCount:         100,
			ByteCount:           2000,
			FileCount:           1,
			SecondaryIndexCount: 5,
			UDFCount:            2,
			Compression:         model.CompressionModeNone,
			Encryption:          model.EncryptionModeNone,
			Consistency:         model.BackupConsistencyFuzzy,
		},
		"daily/backup/key",
		storage,
	)

	config := &model.BackupConfig{
		Storage: map[string]model.Storage{
			"storage1": storage,
		},
	}

	details := NewBackupDetailsFromModel(&detailsModel, config)
	require.NotNil(t, details)
	assert.Equal(t, "daily/backup/key", details.Key)
	assert.Equal(t, created, details.Created)
	assert.Equal(t, created.UnixMilli(), details.Timestamp)
	assert.Equal(t, finished, details.Finished)
	assert.Equal(t, finished.UnixMilli(), details.FinishedTimestamp)
	assert.Equal(t, uint(30), details.Duration)
	assert.Equal(t, from, details.From)
	assert.Equal(t, "test-ns", details.Namespace)
	assert.Equal(t, uint64(100), details.RecordCount)
	assert.Equal(t, "fuzzy", details.Consistency)
	require.NotNil(t, details.Storage)
}

func TestBackupCommonConfig_fromModel(t *testing.T) {
	format := model.TimestampFormatISO
	timezone, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	var dtoConfig BackupCommonConfig
	dtoConfig.fromModel(&model.BackupCommonConfig{
		TimestampFormat: &format,
		Timezone:        serviceLocation(t, "America/New_York"),
	})

	assert.Equal(t, TimestampFormatISO, dtoConfig.TimestampFormat)
	assert.Equal(t, ScheduleTimezone("America/New_York"), dtoConfig.ScheduleTimezone)

	roundTrip := dtoConfig.ToModel()
	require.NotNil(t, roundTrip.TimestampFormat)
	assert.Equal(t, model.TimestampFormatISO, *roundTrip.TimestampFormat)
	assert.Equal(t, timezone.String(), roundTrip.Timezone.ResolvedLocation().String())
	assert.Equal(t, "America/New_York", roundTrip.Timezone.Configured)
}

func TestNewRoutineFromModel(t *testing.T) {
	policy := &model.BackupPolicy{}
	cluster := &model.AerospikeCluster{}
	storage := &model.LocalStorage{Path: "/tmp"}

	config := model.NewConfig()
	require.NoError(t, config.AddPolicy("policy1", policy))
	require.NoError(t, config.AddCluster("cluster1", cluster))
	require.NoError(t, config.AddStorage("storage1", storage))

	routineModel := &model.BackupRoutine{
		BackupPolicy:  policy,
		SourceCluster: cluster,
		Storage:       storage,
		IntervalCron:  "@hourly",
		Scope:         model.Namespaces{"ns1"},
		Disabled:      true,
	}

	routine := NewRoutineFromModel(routineModel, config)
	require.NotNil(t, routine)
	assert.Equal(t, "policy1", routine.BackupPolicy)
	assert.Equal(t, "cluster1", routine.SourceCluster)
	assert.Equal(t, "storage1", routine.Storage)
	assert.Equal(t, "@hourly", routine.IntervalCron)
	require.NotNil(t, routine.Namespaces)
	assert.Equal(t, []NamespaceName{"ns1"}, *routine.Namespaces)
	assert.True(t, routine.Disabled)
}

func TestNewRoutineFromModel_ScheduleTimezone(t *testing.T) {
	policy := &model.BackupPolicy{}
	cluster := &model.AerospikeCluster{}
	storage := &model.LocalStorage{Path: "/tmp"}

	config := model.NewConfig()
	config.ServiceConfig.Backup = &model.BackupCommonConfig{
		Timezone: serviceLocation(t, "America/New_York"),
	}
	require.NoError(t, config.AddPolicy("policy1", policy))
	require.NoError(t, config.AddCluster("cluster1", cluster))
	require.NoError(t, config.AddStorage("storage1", storage))

	newRoutine := func(configured string) *model.BackupRoutine {
		return &model.BackupRoutine{
			BackupPolicy:  policy,
			SourceCluster: cluster,
			Storage:       storage,
			IntervalCron:  "@hourly",
			Scope:         model.Namespaces{"ns1"},
			Timezone:      routineLocation(t, configured, config.ServiceConfig.Backup.Timezone),
		}
	}

	t.Run("inherited value is omitted", func(t *testing.T) {
		routine := NewRoutineFromModel(newRoutine(""), config)
		require.NotNil(t, routine)
		assert.Empty(t, routine.ScheduleTimezone)
	})

	t.Run("explicit value differing from default is kept", func(t *testing.T) {
		routine := NewRoutineFromModel(newRoutine("UTC"), config)
		require.NotNil(t, routine)
		assert.Equal(t, ScheduleTimezone("UTC"), routine.ScheduleTimezone)
	})

	t.Run("explicit value matching default is kept", func(t *testing.T) {
		routine := NewRoutineFromModel(newRoutine("America/New_York"), config)
		require.NotNil(t, routine)
		assert.Equal(t, ScheduleTimezone("America/New_York"), routine.ScheduleTimezone)
	})

	t.Run("configured keyword is preserved", func(t *testing.T) {
		routine := NewRoutineFromModel(newRoutine("utc"), config)
		require.NotNil(t, routine)
		assert.Equal(t, ScheduleTimezone("utc"), routine.ScheduleTimezone)
	})
}

func TestNewClusterFromReader_InvalidYAML(t *testing.T) {
	_, err := NewValidatedFromReader[AerospikeCluster](strings.NewReader("seed-nodes: []"), decoder.YAML)
	require.Error(t, err)
}

func TestNewBackupDetailsFromModel_Nil(t *testing.T) {
	assert.Nil(t, NewBackupDetailsFromModel(nil, &model.BackupConfig{}))
}

func serviceLocation(t *testing.T, configured string) model.Location {
	t.Helper()
	loc, err := model.ResolveTimezone(configured)
	require.NoError(t, err)

	return model.NewServiceLocation(configured, loc)
}

func routineLocation(t *testing.T, configured string, service model.Location) model.Location {
	t.Helper()
	loc, err := model.ResolveTimezone(configured)
	require.NoError(t, err)

	return model.NewRoutineLocation(configured, loc, service)
}

// A finish time before the creation time, from two clocks, gives no duration.
func TestFinishTimestampAndDuration_FinishedBeforeCreated(t *testing.T) {
	created := time.Date(2026, 11, 18, 12, 0, 1, 0, time.UTC)
	finished := created.Add(-200 * time.Millisecond)

	timestamp, duration := finishTimestampAndDuration(created, finished)

	assert.Equal(t, finished.UnixMilli(), timestamp)
	assert.Zero(t, duration)
}
