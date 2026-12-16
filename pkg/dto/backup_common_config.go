package dto

import (
	"errors"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// BackupCommonConfig represents service-level backup settings.
// @Description BackupCommonConfig represents service-level backup settings.
type BackupCommonConfig struct {
	// Encoding for backup date in human-readable format in backup file paths (optional).
	// Allowed values:
	// * ISO (e.g. 2006-01-02T15-04-05)
	// * EU (e.g. 02-Jan-2006-15-04-05)
	// * US (e.g. Jan-02-2006-15-04-05)
	TimestampFormat TimestampFormat `yaml:"timestamp-format,omitempty" json:"timestamp-format,omitempty" extensions:"x-nullable"` //nolint:lll
	// Timezone for evaluating backup cron expressions (optional).
	// Accepted values: UTC (default), Local, or any IANA timezone name resolvable
	// by Go's time.LoadLocation (for example, America/New_York or Japan).
	// Keywords UTC and Local are case-insensitive; IANA names are case-sensitive.
	// Prefer canonical Area/Location names: legacy aliases such as EST resolve as
	// fixed UTC-5 with no DST, which is rarely what "Eastern Time" is meant to be.
	// Changing this service-level default requires a restart.
	ScheduleTimezone ScheduleTimezone `yaml:"schedule-timezone,omitempty" json:"schedule-timezone,omitempty" default:"UTC" example:"America/New_York" extensions:"x-nullable"` //nolint:lll
	// Backup mode for the whole service instance (optional).
	// Allowed values:
	// * scan (default): the service scans the cluster and writes the backup data itself.
	// * server: the Aerospike server writes the backup to S3 storage itself.
	// Changing the mode requires a restart.
	BackupMode BackupMode `yaml:"backup-mode,omitempty" json:"backup-mode,omitempty" enums:"scan,server" default:"scan" extensions:"x-nullable"` //nolint:lll
	// The maximum number of backups (full and incremental, of all routines) running at the
	// same time (optional). A backup over the limit waits in a queue for a free slot.
	// Not set: unlimited. Changing the limit requires a restart.
	MaxConcurrentBackups *int `yaml:"max-concurrent-backups,omitempty" json:"max-concurrent-backups,omitempty" example:"10" minimum:"1" extensions:"x-nullable"` //nolint:lll
}

// Validate validates the backup subsection configuration.
func (b *BackupCommonConfig) Validate() error {
	if b == nil {
		return nil
	}

	if err := b.TimestampFormat.Validate(); err != nil {
		return err
	}

	if err := b.ScheduleTimezone.Validate(); err != nil {
		return err
	}

	if err := b.BackupMode.Validate(); err != nil {
		return err
	}

	return validatePositive("max-concurrent-backups", b.MaxConcurrentBackups)
}

func (b *BackupCommonConfig) ToModel() *model.BackupCommonConfig {
	if b == nil {
		return nil
	}

	return &model.BackupCommonConfig{
		TimestampFormat:      b.TimestampFormat.ToModel(),
		Timezone:             b.ScheduleTimezone.ToServiceLocation(),
		BackupMode:           b.BackupMode.ToModel(),
		MaxConcurrentBackups: b.MaxConcurrentBackups,
	}
}

func (b *BackupCommonConfig) fromModel(m *model.BackupCommonConfig) {
	b.TimestampFormat = NewTimestampFormatFromModel(m.TimestampFormat)
	b.ScheduleTimezone = ScheduleTimezone(m.Timezone.Configured)
	b.BackupMode = NewBackupModeFromModel(m.BackupMode)
	b.MaxConcurrentBackups = m.MaxConcurrentBackups
}

// Compare compares two BackupCommonConfig instances and returns detailed errors.
func (b *BackupCommonConfig) Compare(other *BackupCommonConfig) error {
	if b == nil && other == nil {
		return nil
	}
	if b == nil {
		return errors.New("backup added")
	}
	if other == nil {
		return errors.New("backup removed")
	}
	return errors.Join(
		compareValues("TimestampFormat", b.TimestampFormat, other.TimestampFormat),
		compareValues("ScheduleTimezone", b.ScheduleTimezone, other.ScheduleTimezone),
		compareValues("BackupMode", b.BackupMode, other.BackupMode),
		comparePointers("MaxConcurrentBackups", b.MaxConcurrentBackups, other.MaxConcurrentBackups),
	)
}
