package model

import (
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/ptr"
)

// RestorePolicy represents a policy for the restore operation.
type RestorePolicy struct {
	// Mode is how the server restores a server-side backup; empty for a scan restore.
	Mode RestoreMode
	// The number of concurrent record readers from backup files. Default: 20
	Parallel *int
	// Do not restore any record data (metadata or bin data).
	// By default, record data, secondary index definitions, and UDF modules
	// will be restored.
	NoRecords *bool
	// Do not restore any secondary index definitions.
	NoIndexes *bool
	// Do not restore any UDF modules.
	NoUdfs *bool
	// Socket timeout for write transactions.
	SocketTimeout *time.Duration
	// Total socket timeout for write transactions.
	TotalTimeout *time.Duration
	// Disables the use of batch writes when restoring records to the Aerospike cluster.
	// By default, the cluster is checked for batch write support.
	DisableBatchWrites *bool
	// The max number of outstanding async record batch write calls at a time.
	MaxAsyncBatches *int
	// The max allowed number of records per an async batch write call.
	// Default is 128 with batch writes enabled, or 16 without batch writes.
	BatchSize *int
	// Namespace details for the restore operation.
	// By default, the data is restored to the namespace from which it was taken.
	Namespace *RestoreNamespace
	// The sets to restore (optional, an empty list implies restoring all sets).
	SetList []string
	// The bins to restore (optional, an empty list implies restoring all bins).
	BinList []string
	// FilterExpression is the base64 encoded filter expression of a server restore.
	FilterExpression string
	// Replace records. This controls how records from the backup overwrite existing records in
	// the namespace. By default, restoring a record from a backup only replaces the bins
	// contained in the backup; all other bins of an existing record remain untouched.
	Replace *bool
	// Existing records take precedence. With this option, only records that do not exist in
	// the namespace are restored, regardless of generation numbers. If a record exists in
	// the namespace, the record from the backup is ignored.
	Unique *bool
	// Records from backups take precedence. This option disables the generation check.
	// With this option, records from the backup always overwrite records that already exist in
	// the namespace, regardless of generation numbers.
	NoGeneration *bool
	// Throttles read operations from the backup file(s) to not exceed the given I/O bandwidth in MiB/s.
	Bandwidth *int64
	// Throttles read operations from the backup file(s) to not exceed the given number of transactions
	// per second.
	Tps *int
	// Encryption details.
	EncryptionPolicy *EncryptionPolicy
	// Compression details.
	// This field is ignored during point-in-time restores as the system automatically detects compression.
	CompressionPolicy *CompressionPolicy
	// Configuration of retries for each restore write operation.
	RetryPolicy *RetryPolicy
	// MaxInflight is the maximum number of outstanding writes per node of a fuzzy server restore.
	MaxInflight *int
	// IgnoreRecordError lets a fuzzy server restore go on when a record fails to write.
	IgnoreRecordError *bool
	// ApplyMetadataLast makes a fuzzy server restore create the secondary indexes and UDFs after
	// the records.
	ApplyMetadataLast *bool
	// Amount of extra time-to-live to add to records that have expirable void-times.
	// Must be set in seconds.
	ExtraTTL *int64
}

func (p *RestorePolicy) GetRetryPolicyOrDefault() *RetryPolicy {
	if p.RetryPolicy != nil {
		return p.RetryPolicy
	}

	return defaultConfig.restorePolicy.RetryPolicy
}

// IsUniqueOrDefault reports whether the restore creates records only (CREATE_ONLY), leaving
// existing ones as they are.
func (p *RestorePolicy) IsUniqueOrDefault() bool {
	return ptr.ValueOr(p.Unique, *defaultConfig.restorePolicy.Unique)
}

func (p *RestorePolicy) GetParallelOrDefault() int {
	return ptr.ValueOr(p.Parallel, *defaultConfig.restorePolicy.Parallel)
}

func (p *RestorePolicy) GetMaxAsyncBatchesOrDefault() int {
	return ptr.ValueOr(p.MaxAsyncBatches, *defaultConfig.restorePolicy.MaxAsyncBatches)
}

func (p *RestorePolicy) GetBatchSizeOrDefault() int {
	return ptr.ValueOr(p.BatchSize, *defaultConfig.restorePolicy.BatchSize)
}

func (p *RestorePolicy) GetSocketTimeoutOrDefault() time.Duration {
	if p != nil && p.SocketTimeout != nil {
		return *p.SocketTimeout
	}

	return DefaultSocketTimeout
}
