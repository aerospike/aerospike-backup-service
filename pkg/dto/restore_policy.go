package dto

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// BaseRestorePolicy represents the common policy for restore operations.
//
//nolint:lll // the struct tags carry each field's API metadata.
type BaseRestorePolicy struct {
	// How the server restores a server-side backup. Required when the service's backup-mode is
	// server, and not allowed otherwise.
	// * strict: the namespace is taken from clients, cleared and loaded from the backups, so it
	//   holds exactly the backed-up data. Every record the namespace held is deleted. It restores
	//   strict backups only, and by path only a full backup.
	// * fuzzy: the backed-up records are written into the live namespace, which clients keep
	//   using, as a scan restore writes them by default. A record the namespace also holds is
	//   updated only when its generation is lower than the backup copy's, and its bins the backup
	//   copy lacks stay. Records only the namespace holds stay.
	Mode RestoreMode `json:"mode,omitempty" enums:"strict,fuzzy" example:"strict" extensions:"x-nullable,x-backup-mode=server"`
	// The number of concurrent record readers from backup files.
	// This value controls the level of parallelism used by the backup service when
	// reading backup files.
	// The optimal value depends on hardware and network configuration.
	// In the server backup mode it is the number of restore threads on each node.
	Parallel *int `json:"parallel,omitempty" example:"8" default:"8"`
	// Do not restore any record data (metadata or bin data).
	// By default, record data, secondary index definitions, and UDF modules will be restored.
	NoRecords *bool `json:"no-records,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// Do not restore any secondary index definitions.
	NoIndexes *bool `json:"no-indexes,omitempty" default:"false"`
	// Do not restore any UDF modules.
	NoUdfs *bool `json:"no-udfs,omitempty" default:"false"`
	// Timeout (ms) for Aerospike commands to write records, create indexes and create UDFs.
	// Socket timeout in milliseconds. If this value is 0, it is set to total-timeout.
	// If both are 0, there is no socket idle time limit.
	SocketTimeout *int64 `yaml:"socket-timeout,omitempty" json:"socket-timeout,omitempty" example:"1000" default:"600000" extensions:"x-backup-mode=scan"`
	// Total socket timeout in milliseconds. Default is 0, that is, no timeout.
	TotalTimeout *int64 `yaml:"total-timeout,omitempty" json:"total-timeout,omitempty" example:"2000" default:"0" extensions:"x-backup-mode=scan"`
	// Disables the use of batch writes when restoring records to the Aerospike cluster.
	// By default, the cluster is checked for batch write support.
	DisableBatchWrites *bool `json:"disable-batch-writes,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// The max number of outstanding async record batch write calls at a time.
	MaxAsyncBatches *int `json:"max-async-batches,omitempty" example:"32" default:"128" extensions:"x-backup-mode=scan"`
	// The max allowed number of records per an async batch write call.
	// Only applicable when using batch writes.
	BatchSize *int `json:"batch-size,omitempty" example:"32" default:"128" extensions:"x-backup-mode=scan"`
	// Namespace optionally specifies an alternative namespace name for the restore operation.
	// By default, the data is restored to the namespace from which it was taken.
	// Only a single namespace can be remapped: the restore must contain exactly one namespace,
	// equal to `source`, otherwise it is rejected. For a restore by path, point
	// `backup-data-path` at a single namespace's backup. For a point-in-time restore, the
	// routine must back up a single namespace.
	Namespace *RestoreNamespace `json:"namespace,omitempty" extensions:"x-backup-mode=scan"`
	// The sets to restore (optional, an empty list implies restoring all sets).
	// When mode is strict the namespace is cleared first, so the sets left out of the list are
	// deleted. Use mode fuzzy to restore some sets and keep the rest.
	SetList []string `json:"set-list,omitempty" example:"set1,set2" extensions:"x-nullable"`
	// The bins to restore (optional, an empty list implies restoring all bins).
	BinList []string `json:"bin-list,omitempty" example:"bin1,bin2"  extensions:"x-nullable,x-backup-mode=scan"`
	// Base64 encoded filter expression: a record is restored at its newest backed-up version that
	// matches it, or not at all. When mode is strict the namespace is cleared first, so the
	// records left out are deleted.
	FilterExpression string `yaml:"filter-exp,omitempty" json:"filter-exp,omitempty" example:"kwOTUQKjYWdlGQ==" extensions:"x-nullable,x-backup-mode=server"`
	// Replace records. This controls how records from the backup overwrite existing records in
	// the namespace. By default, restoring a record from a backup only replaces the bins
	// contained in the backup; all other bins of an existing record remain untouched.
	Replace *bool `json:"replace,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// Existing records take precedence. With this option, only records that do not exist in
	// the namespace are restored, regardless of generation numbers. If a record exists in
	// the namespace, the record from the backup is ignored.
	Unique *bool `json:"unique,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// Records from backups take precedence. This option disables the generation check.
	// With this option, records from the backup always overwrite records that already exist in
	// the namespace, regardless of generation numbers.
	NoGeneration *bool `json:"no-generation,omitempty" default:"false" extensions:"x-backup-mode=scan"`
	// Throttles read operations from the backup file(s) to not exceed the given I/O bandwidth in MiB/s.
	// Default: no limit.
	Bandwidth *int64 `json:"bandwidth,omitempty" example:"50000" extensions:"x-nullable,x-backup-mode=scan"`
	// Throttles read operations from the backup file(s) to not exceed the given number of transactions per second.
	// Default: no limit.
	// In the server backup mode the limit applies to each node, not to the cluster.
	Tps *int `json:"tps,omitempty" example:"4000" extensions:"x-nullable"`
	// Encryption details (algorithm and key). Default is no encryption.
	EncryptionPolicy *EncryptionPolicy `yaml:"encryption,omitempty" json:"encryption,omitempty" extensions:"x-backup-mode=scan"`
	// Configuration of retries for each restore write operation.
	// If nil, the default policy is used (5 retries, starting with a two-second delay that doubles between attempts).
	// Rejected for server-side backup in strict mode.
	RetryPolicy *RetryPolicy `yaml:"retry-policy,omitempty" json:"retry-policy,omitempty"`
	// The maximum number of outstanding writes on each node, from 1 to 100000.
	// If nil, the server default applies.
	// Only for a server-side restore in fuzzy mode.
	MaxInflight *int `yaml:"max-inflight,omitempty" json:"max-inflight,omitempty" example:"1000" minimum:"1" maximum:"100000" extensions:"x-nullable,x-backup-mode=server"`
	// Continue the restore when a record fails to write. The failed records are counted
	// as `ignored-records`.
	// Only for a server-side restore in fuzzy mode.
	IgnoreRecordError *bool `yaml:"ignore-record-error,omitempty" json:"ignore-record-error,omitempty" extensions:"x-nullable,x-backup-mode=server"`
	// Create the secondary indexes and UDF modules after the records instead of before.
	// Only for a server-side restore in fuzzy mode.
	ApplyMetadataLast *bool `yaml:"apply-metadata-last,omitempty" json:"apply-metadata-last,omitempty" extensions:"x-nullable,x-backup-mode=server"`
	// Amount of extra time-to-live to add to records that have expirable void-times.
	// Must be set in seconds.
	ExtraTTL *int64 `yaml:"extra-ttl" json:"extra-ttl,omitempty" example:"86400" default:"0"`
}

// RestorePolicy represents a policy for the restore operation.
// @Description RestorePolicy represents a policy for the restore operation.
//
//nolint:lll // the struct tags carry each field's API metadata.
type RestorePolicy struct {
	BaseRestorePolicy
	// Compression details (algorithm). Default is no compression.
	CompressionPolicy *RestoreCompressionPolicy `yaml:"compression,omitempty" json:"compression,omitempty" extensions:"x-backup-mode=scan"`
}

// TimestampRestorePolicy represents a policy for the point-in-time restore operation.
// @Description TimestampRestorePolicy represents a policy for the point-in-time restore operation.
type TimestampRestorePolicy struct {
	BaseRestorePolicy
}

// maxInflightLimit is the highest max-inflight the server accepts.
const maxInflightLimit = 100000

// Validate validates the base restore policy.
//

func (p *BaseRestorePolicy) Validate() error {
	if p == nil {
		return nil
	}
	if err := p.Mode.Validate(); err != nil {
		return err
	}
	if err := errors.Join(
		validateNonNegative("bandwidth", p.Bandwidth),
		validatePositive("parallel", p.Parallel),
		validateNonNegative("total-timeout", p.TotalTimeout),
		validateNonNegative("socket-timeout", p.SocketTimeout),
		validatePositive("max-async-batches", p.MaxAsyncBatches),
		validatePositive("batch-size", p.BatchSize),
		validatePositive("tps", p.Tps),
		validatePositive("max-inflight", p.MaxInflight),
		validateAtMost("max-inflight", p.MaxInflight, maxInflightLimit),
		validateNonNegative("extra-ttl", p.ExtraTTL),
	); err != nil {
		return err
	}

	if err := p.validateExistingRecordPolicy(); err != nil {
		return err
	}

	if p.Namespace != nil { // namespace is optional.
		if err := p.Namespace.Validate(); err != nil {
			return fmt.Errorf("restore namespace invalid: %w", err)
		}
	}

	if err := validateNames("set-list", p.SetList, checkSetName); err != nil {
		return err
	}
	if err := validateNames("bin-list", p.BinList, checkBinName); err != nil {
		return err
	}
	if err := validateFilterExpression(withoutWhitespace(p.FilterExpression)); err != nil {
		return err
	}

	if err := p.EncryptionPolicy.Validate(); err != nil {
		return fmt.Errorf("invalid encryption policy: %w", err)
	}
	if err := p.RetryPolicy.Validate(); err != nil {
		return fmt.Errorf("retry policy invalid: %w", err)
	}

	return nil
}

// Validate validates the restore policy.
func (p *RestorePolicy) Validate() error {
	if p == nil {
		return nil
	}
	if err := p.BaseRestorePolicy.Validate(); err != nil {
		return err
	}
	if err := p.CompressionPolicy.Validate(); err != nil {
		return fmt.Errorf("invalid compression policy: %w", err)
	}
	return nil
}

// Validate validates the timestamp restore policy.
func (p *TimestampRestorePolicy) Validate() error {
	if p == nil {
		return nil
	}
	return p.BaseRestorePolicy.Validate()
}

// withoutWhitespace drops the line breaks and spaces that wrapping adds to a base64 value. Base64
// holds none of its own, and the server's restore command cannot carry a line break.
func withoutWhitespace(value string) string {
	return strings.Join(strings.Fields(value), "")
}

func (p *BaseRestorePolicy) validateExistingRecordPolicy() error {
	if p.Replace != nil && *p.Replace && p.Unique != nil && *p.Unique {
		return errValidationMutuallyExclusive("replace", "unique")
	}
	if p.NoGeneration != nil && *p.NoGeneration && p.Unique != nil && *p.Unique {
		return errValidationMutuallyExclusive("no-generation", "unique")
	}

	return nil
}

func (p *BaseRestorePolicy) ToModel() *model.RestorePolicy {
	if p == nil {
		return &model.RestorePolicy{}
	}

	return &model.RestorePolicy{
		Mode:               p.Mode.ToModel(),
		Parallel:           p.Parallel,
		NoRecords:          p.NoRecords,
		NoIndexes:          p.NoIndexes,
		NoUdfs:             p.NoUdfs,
		TotalTimeout:       millisToDuration(p.TotalTimeout),
		SocketTimeout:      millisToDuration(p.SocketTimeout),
		DisableBatchWrites: p.DisableBatchWrites,
		MaxAsyncBatches:    p.MaxAsyncBatches,
		BatchSize:          p.BatchSize,
		Namespace:          p.Namespace.ToModel(),
		SetList:            p.SetList,
		BinList:            p.BinList,
		FilterExpression:   withoutWhitespace(p.FilterExpression),
		Replace:            p.Replace,
		Unique:             p.Unique,
		NoGeneration:       p.NoGeneration,
		Bandwidth:          p.Bandwidth,
		Tps:                p.Tps,
		EncryptionPolicy:   p.EncryptionPolicy.ToModel(),
		RetryPolicy:        p.RetryPolicy.ToModel(),
		MaxInflight:        p.MaxInflight,
		IgnoreRecordError:  p.IgnoreRecordError,
		ApplyMetadataLast:  p.ApplyMetadataLast,
		ExtraTTL:           p.ExtraTTL,
	}
}

func (p *RestorePolicy) ToModel() *model.RestorePolicy {
	if p == nil {
		return &model.RestorePolicy{}
	}

	m := p.BaseRestorePolicy.ToModel()
	m.CompressionPolicy = p.CompressionPolicy.ToModel()
	return m
}

func (p *TimestampRestorePolicy) ToModel() *model.RestorePolicy {
	if p == nil {
		return &model.RestorePolicy{}
	}
	return p.BaseRestorePolicy.ToModel()
}
