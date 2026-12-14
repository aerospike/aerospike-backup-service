package storage

import (
	"context"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/backup-go"
	"github.com/aerospike/backup-go/io/storage/options"
	"github.com/aerospike/backup-go/models"
)

// Accessor opens backup-go readers and writers for one kind of storage backend
// (local, S3, GCP, Azure). [Operations] picks the accessor that supports a given storage.
type Accessor interface {
	supports(storage model.Storage) bool

	createReader(ctx context.Context, storage model.Storage, opts ...options.Opt) (backup.StreamingReader, error)

	createWriter(ctx context.Context, storage model.Storage, opts ...options.Opt) (backup.Writer, error)
}

// withReaderRetryPolicy gives a cloud storage reader backup-go's default retry policy, judged by
// shouldRetry. It covers only reads of an open stream: the SDK client retries each request itself.
func withReaderRetryPolicy(shouldRetry func(error) bool) options.Opt {
	policy := models.NewDefaultRetryPolicy()
	policy.ShouldRetry = shouldRetry

	return options.WithRetryPolicy(policy)
}
