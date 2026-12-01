package dto

import (
	"fmt"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/optional"
)

// BackupPolicy represents a scheduled backup policy.
// @Description BackupPolicy represents a scheduled backup policy.
//
//nolint:lll
type BackupPolicy struct {
	// Maximum number of scan calls to run in parallel. Each scan call processes a subset of the total
	// data partitions. The optimal value depends on hardware and network configuration.
	// In the server backup mode it is the number of scan threads on each node for each namespace. A
	// routine's namespaces are backed up at once, so a run takes `parallel` + `parallel-write`
	// threads on each node for every namespace. The server refuses a namespace whose threads do not
	// fit in its `max-backup-threads` setting beside the backups already running, and that
	// namespace's backup fails.
	Parallel *int `yaml:"parallel,omitempty" json:"parallel,omitempty" example:"1" default:"8" minimum:"1"`
	// Maximum number of threads to use for writing backup files. If not specified, same values as `parallel` is used.
	// In the server backup mode it is the number of upload threads on each node for each namespace,
	// and when it is not set the server uses its own default, whatever `parallel` is.
	ParallelWrite *int `yaml:"parallel-write,omitempty" json:"parallel-write,omitempty" example:"1" default:"8" minimum:"1"`
	// Socket timeout in milliseconds. If this value is 0, it is set to total-timeout.
	// If both are 0, there is no socket idle time limit.
	SocketTimeout *int64 `yaml:"socket-timeout,omitempty" json:"socket-timeout,omitempty" default:"600000" extensions:"x-backup-mode=scan"`
	// Total socket timeout in milliseconds. Default is 0, that is, no timeout.
	TotalTimeout *int64 `yaml:"total-timeout,omitempty" json:"total-timeout,omitempty" default:"0" extensions:"x-backup-mode=scan"`
	// RetryPolicy defines the configuration for database scan retry attempts in case of failures.
	// If nil, the default policy is used (5 retries with a one-minute delay between attempts).
	RetryPolicy *RetryPolicy `yaml:"retry-policy,omitempty" json:"retry-policy,omitempty" extensions:"x-backup-mode=scan"`
	// Specifies how long to retain full and incremental backups.
	// Cleanup runs asynchronously after each successful full backup, never deleting backups preemptively.
	// Ensure storage capacity for at least one extra full backup beyond the retention configuration.
	RetentionPolicy *RetentionPolicy `yaml:"retention,omitempty" json:"retention,omitempty"`
	// Do not back up any record data (metadata or bin data).
	NoRecords *bool `yaml:"no-records,omitempty" json:"no-records,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// Do not back up any secondary index definitions.
	NoIndexes *bool `yaml:"no-indexes,omitempty" json:"no-indexes,omitempty" default:"false"`
	// Do not back up any UDF modules.
	NoUdfs *bool `yaml:"no-udfs,omitempty" json:"no-udfs,omitempty" default:"false"`
	// Back up Aerospike cluster configuration.
	WithClusterConfig *bool `yaml:"with-cluster-configuration,omitempty" json:"with-cluster-configuration,omitempty" default:"false"`
	// Throttles backup write speed to a maximum of the specified bandwidth in MiB/s.
	// Default is no limit.
	Bandwidth *int64 `yaml:"bandwidth,omitempty" json:"bandwidth,omitempty" example:"10000" extensions:"x-nullable,x-backup-mode=scan"`
	// Limits the number of records returned per second (RPS).
	// Default is no limit.
	// In the server backup mode the limit applies to each node and each namespace, not to the cluster.
	RecordsPerSecond *int `yaml:"records-per-second,omitempty" json:"records-per-second,omitempty" example:"1000" extensions:"x-nullable"`
	// File size limit (in MB) for the backup directory. If an .asb backup file crosses this size threshold,
	// a new backup file will be created.
	FileLimit *int `yaml:"file-limit,omitempty" json:"file-limit,omitempty" default:"250" extensions:"x-backup-mode=scan"`
	// Encryption details (algorithm and key). Default is no encryption.
	EncryptionPolicy *EncryptionPolicy `yaml:"encryption,omitempty" json:"encryption,omitempty" extensions:"x-backup-mode=scan"`
	// Compression details (algorithm and mode). Default is no compression.
	// Enabling compression reduces storage and network usage, but increases CPU usage during the backup.
	// Depending on the system configuration, compression may improve or degrade overall performance.
	CompressionPolicy *CompressionPolicy `yaml:"compression,omitempty" json:"compression,omitempty" extensions:"x-backup-mode=scan"`
	// Sealed determines whether backup should include keys updated during the backup process.
	// When true, the backup contains only records that last modified before backup started.
	// When false (default), records updated during backup might be included in the backup, but it's not guaranteed.
	Sealed *bool `yaml:"sealed,omitempty" json:"sealed,omitempty" default:"false"`
	// If set to true, base-64 encoding is not applied to BLOBs (Bytes, HLL, RawMap, RawList), resulting in smaller backup files.
	Compact *bool `yaml:"compact,omitempty" json:"compact,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// Allows incremental backups to run concurrently.
	// When false (default), incremental backups are skipped if another backup for same routine is in progress.
	ConcurrentIncremental *bool `yaml:"concurrent-incremental,omitempty" json:"concurrent-incremental,omitempty" default:"false" extensions:"x-nullable"`
	// The mode for incremental backups (optional, default is differential).
	IncrMode IncrMode `yaml:"incr-mode,omitempty" json:"incr-mode,omitempty" example:"differential" extensions:"x-nullable"`
	// Enables built-in compression during scan operation.
	// Valid for Aerospike Server Enterprise Edition only.
	UseCompression *bool `yaml:"use-scan-compression,omitempty" json:"use-scan-compression,omitempty" default:"false" extensions:"x-nullable,x-backup-mode=scan"`
	// Maximum number of concurrent requests to server nodes.
	// Default is to issue requests to all server nodes in parallel.
	MaxConcurrentNodes *int `yaml:"max-concurrent-nodes,omitempty" json:"max-concurrent-nodes,omitempty" extensions:"x-nullable,x-backup-mode=scan"`
	// How consistent the backup must be. When it is not set, the server makes a strict backup.
	// * strict: every record as of one point in time. The backup fails on any error, and takes
	//   about 40 seconds or longer, even for a small namespace.
	// * best-effort: a strict backup that is kept as a fuzzy one when it fails after the base scan
	//   is complete on every node.
	// * fuzzy: the base scan only, each record as of when it was read.
	// A fuzzy backup restores only in restore mode fuzzy, and only on its own, so a restore by
	// timestamp that needs any other backup with it fails.
	Consistency BackupConsistency `yaml:"consistency,omitempty" json:"consistency,omitempty" enums:"strict,best-effort,fuzzy" example:"strict" extensions:"x-nullable,x-backup-mode=server"`
}

// Validate checks if the BackupPolicy is valid and has feasible parameters for the backup to commence.
func (p *BackupPolicy) Validate() error {
	if p == nil {
		return nil
	}
	if p.Parallel != nil && *p.Parallel <= 0 {
		return errValidationNonPositive("parallel", *p.Parallel)
	}
	if p.ParallelWrite != nil && *p.ParallelWrite <= 0 {
		return errValidationNonPositive("parallel-write", *p.ParallelWrite)
	}
	if p.SocketTimeout != nil && *p.SocketTimeout < 0 {
		return errValidationNegative("socket-timeout", *p.SocketTimeout)
	}
	if p.SocketTimeout != nil && *p.SocketTimeout > maxTimeout {
		return errValidationExceed("socket-timeout", *p.SocketTimeout, maxTimeout)
	}
	if p.TotalTimeout != nil && *p.TotalTimeout < 0 {
		return errValidationNegative("total-timeout", *p.TotalTimeout)
	}
	if p.TotalTimeout != nil && *p.TotalTimeout > maxTimeout {
		return errValidationExceed("total-timeout", *p.TotalTimeout, maxTimeout)
	}
	if err := p.RetryPolicy.Validate(); err != nil {
		return fmt.Errorf("retryPolicy validation failed: %w", err)
	}

	if err := validateBandwidth(p.Bandwidth); err != nil {
		return err
	}

	if p.RecordsPerSecond != nil && *p.RecordsPerSecond < 0 {
		return errValidationNegative("records-per-second", *p.RecordsPerSecond)
	}
	if p.FileLimit != nil && *p.FileLimit < 0 {
		return errValidationNegative("file-limit", *p.FileLimit)
	}
	if err := p.RetentionPolicy.Validate(); err != nil {
		return fmt.Errorf("invalid retention policy: %w", err)
	}
	if err := p.EncryptionPolicy.Validate(); err != nil {
		return fmt.Errorf("invalid encryption policy: %w", err)
	}
	if err := p.CompressionPolicy.Validate(); err != nil {
		return fmt.Errorf("invalid compression policy: %w", err)
	}
	if err := p.IncrMode.Validate(); err != nil {
		return err
	}

	if p.MaxConcurrentNodes != nil && *p.MaxConcurrentNodes < 0 {
		return errValidationNegative("max-concurrent-nodes", *p.MaxConcurrentNodes)
	}

	return p.Consistency.Validate()
}

// ValidateBackupPolicyParallelism checks that an explicitly set policy parallel value
// does not exceed the cluster max-parallel-scans limit.
func ValidateBackupPolicyParallelism(policy *model.BackupPolicy, cluster *model.AerospikeCluster) error {
	if cluster == nil || policy == nil {
		return nil
	}
	if cluster.MaxParallelScans != nil && policy.Parallel != nil && *cluster.MaxParallelScans < *policy.Parallel {
		return fmt.Errorf("backup policy parallelism %d exceeds cluster max parallelism %d",
			*policy.Parallel, *cluster.MaxParallelScans)
	}

	return nil
}

func validateBandwidth(bandwidth *int64) error {
	if bandwidth == nil {
		return nil
	}

	if *bandwidth < 0 {
		return errValidationNegative(
			"bandwidth",
			*bandwidth,
		)
	}

	return nil
}

func (p *BackupPolicy) ToModel() *model.BackupPolicy {
	if p == nil {
		return &model.BackupPolicy{}
	}

	return &model.BackupPolicy{
		Parallel:              p.Parallel,
		ParallelWrite:         p.ParallelWrite,
		SocketTimeout:         millisToDuration(p.SocketTimeout),
		TotalTimeout:          millisToDuration(p.TotalTimeout),
		RetryPolicy:           p.RetryPolicy.ToModel(),
		RetentionPolicy:       p.RetentionPolicy.toModel(),
		NoRecords:             p.NoRecords,
		NoIndexes:             p.NoIndexes,
		NoUdfs:                p.NoUdfs,
		WithClusterConfig:     p.WithClusterConfig,
		Bandwidth:             p.Bandwidth,
		RecordsPerSecond:      p.RecordsPerSecond,
		FileLimit:             p.FileLimit,
		EncryptionPolicy:      p.EncryptionPolicy.ToModel(),
		CompressionPolicy:     p.CompressionPolicy.ToModel(),
		Sealed:                p.Sealed,
		Compact:               p.Compact,
		ConcurrentIncremental: p.ConcurrentIncremental,
		IncrMode:              p.IncrMode.ToModel(),
		UseCompression:        p.UseCompression,
		MaxConcurrentNodes:    p.MaxConcurrentNodes,
		Consistency:           p.Consistency.ToModel(),
	}
}

func millisToDuration(ms *int64) *time.Duration {
	if ms == nil {
		return nil
	}
	duration := time.Duration(*ms) * time.Millisecond
	return &duration
}

func durationToMillis(duration *time.Duration) *int64 {
	if duration == nil {
		return nil
	}
	ms := duration.Milliseconds()
	return &ms
}

func NewBackupPolicyFromModel(m *model.BackupPolicy) *BackupPolicy {
	if m == nil {
		return nil
	}

	b := &BackupPolicy{}
	b.fromModel(m)
	return b
}

func (p *BackupPolicy) fromModel(m *model.BackupPolicy) {
	p.Parallel = m.Parallel
	p.ParallelWrite = m.ParallelWrite
	p.SocketTimeout = durationToMillis(m.SocketTimeout)
	p.TotalTimeout = durationToMillis(m.TotalTimeout)
	p.RetryPolicy = newRetryPolicyFromModel(m.RetryPolicy)
	p.RetentionPolicy = newRetentionPolicyFromModel(m.RetentionPolicy)
	p.NoRecords = m.NoRecords
	p.NoIndexes = m.NoIndexes
	p.NoUdfs = m.NoUdfs
	p.WithClusterConfig = m.WithClusterConfig
	p.Bandwidth = m.Bandwidth
	p.RecordsPerSecond = m.RecordsPerSecond
	p.FileLimit = m.FileLimit
	p.EncryptionPolicy = newEncryptionPolicyFromModel(m.EncryptionPolicy)
	p.CompressionPolicy = newCompressionPolicyFromModel(m.CompressionPolicy)
	p.Sealed = m.Sealed
	p.Compact = m.Compact
	p.ConcurrentIncremental = m.ConcurrentIncremental
	p.IncrMode = NewIncrModeFromModel(m.IncrMode)
	p.UseCompression = m.UseCompression
	p.MaxConcurrentNodes = m.MaxConcurrentNodes
	p.Consistency = BackupConsistency(m.Consistency)
}

// RetentionPolicy specifies how many full and incremental backups to keep.
// @Description RetentionPolicy specifies how many full and incremental backups to keep.
type RetentionPolicy struct {
	// Number of full backups to store:
	// - If nil, retain all full backups.
	// - If N is specified, retain the last N full backups.
	// - The minimum value is 1.
	FullBackups *int `json:"full,omitempty" yaml:"full,omitempty"  minimum:"1" extensions:"x-nullable"`

	// Number of full backups to store incremental backups for:
	// - If nil, retain all incremental backups for existing full backups.
	// - If N is specified, retain incremental backups for the last N full backups.
	// - If set to 0, do not retain any incremental backups.
	// - Must not exceed the value of FullBackups.
	IncrBackups *int `json:"incremental,omitempty" yaml:"incremental,omitempty" extensions:"x-nullable"`
}

func (rp *RetentionPolicy) Validate() error {
	if rp == nil {
		return nil
	}
	if rp.FullBackups != nil && *rp.FullBackups < 1 {
		return fmt.Errorf("full backups retention %d is invalid, must be at least 1", *rp.FullBackups)
	}

	if rp.IncrBackups != nil {
		if *rp.IncrBackups < 0 {
			return errValidationNegative("incremental", *rp.IncrBackups)
		}
		if rp.FullBackups != nil && *rp.IncrBackups > *rp.FullBackups {
			return fmt.Errorf("incremental backups retention %d cannot exceed full backups retention %d",
				*rp.IncrBackups, *rp.FullBackups)
		}
	}

	return nil
}
func (rp *RetentionPolicy) toModel() *model.RetentionPolicy {
	if rp == nil {
		return nil
	}

	return &model.RetentionPolicy{
		FullBackups: optional.FromPtr(rp.FullBackups),
		IncrBackups: optional.FromPtr(rp.IncrBackups),
	}
}

func newRetentionPolicyFromModel(m *model.RetentionPolicy) *RetentionPolicy {
	if m == nil {
		return nil
	}

	return &RetentionPolicy{
		FullBackups: m.FullBackups.ToPtr(),
		IncrBackups: m.IncrBackups.ToPtr(),
	}
}
