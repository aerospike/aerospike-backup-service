package dto

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateNumber(t *testing.T) {
	tests := []struct {
		name     string
		validate func(string, *int) error
		value    *int
		wantErr  error
	}{
		{name: "positive set", validate: validatePositive[int], value: new(1)},
		{name: "positive unset", validate: validatePositive[int]},
		{name: "positive zero", validate: validatePositive[int], value: new(0), wantErr: errNonPositive},
		{name: "non-negative zero", validate: validateNonNegative[int], value: new(0)},
		{name: "non-negative unset", validate: validateNonNegative[int]},
		{name: "non-negative negative", validate: validateNonNegative[int], value: new(-1), wantErr: errNegative},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.validate("field", tt.value)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

// TestValidate_RangeChecks pins the range check of every validated integer field: the name it
// reports and whether it accepts 0.
func TestValidate_RangeChecks(t *testing.T) {
	cluster := func(v int) *AerospikeCluster {
		return &AerospikeCluster{SeedNodes: []SeedNode{{HostName: "a", Port: 3000}}, MaxParallelScans: &v}
	}
	agent := func(v int) *SecretAgent {
		return &SecretAgent{ConnectionType: "tcp", Address: "localhost", Timeout: &v}
	}
	s3 := func(v int) *S3Storage {
		return &S3Storage{Bucket: "bucket", S3Region: "eu-central-1", Path: "backups", MaxConnsPerHost: &v}
	}

	tests := []rangeCheck{
		positive("cluster", "max-parallel-scans", func(v int) error { return cluster(v).Validate() }),
		positive("backup", "parallel", func(v int) error { return (&BackupPolicy{Parallel: &v}).Validate() }),
		positive("backup", "parallel-write", func(v int) error {
			return (&BackupPolicy{ParallelWrite: &v}).Validate()
		}),
		nonNegative("backup", "socket-timeout", func(v int) error {
			return (&BackupPolicy{SocketTimeout: new(int64(v))}).Validate()
		}),
		nonNegative("backup", "total-timeout", func(v int) error {
			return (&BackupPolicy{TotalTimeout: new(int64(v))}).Validate()
		}),
		nonNegative("backup", "bandwidth", func(v int) error {
			return (&BackupPolicy{Bandwidth: new(int64(v))}).Validate()
		}),
		nonNegative("backup", "records-per-second", func(v int) error {
			return (&BackupPolicy{RecordsPerSecond: &v}).Validate()
		}),
		nonNegative("backup", "file-limit", func(v int) error { return (&BackupPolicy{FileLimit: &v}).Validate() }),
		nonNegative("backup", "max-concurrent-nodes", func(v int) error {
			return (&BackupPolicy{MaxConcurrentNodes: &v}).Validate()
		}),
		positive("rate limiter", "tps", func(v int) error { return (&RateLimiterConfig{Tps: &v}).Validate() }),
		positive("rate limiter", "size", func(v int) error { return (&RateLimiterConfig{Size: &v}).Validate() }),
		nonNegative("listener", "timeout", func(v int) error {
			return (&ListenerConfig{Timeout: new(int64(v))}).validate()
		}),
		nonNegative("listener", "read-timeout", func(v int) error {
			return (&ListenerConfig{ReadTimeout: new(int64(v))}).validate()
		}),
		nonNegative("listener", "write-timeout", func(v int) error {
			return (&ListenerConfig{WriteTimeout: new(int64(v))}).validate()
		}),
		nonNegative("listener", "idle-timeout", func(v int) error {
			return (&ListenerConfig{IdleTimeout: new(int64(v))}).validate()
		}),
		positive("restore", "max-async-batches", func(v int) error {
			return (&BaseRestorePolicy{MaxAsyncBatches: &v}).Validate()
		}),
		positive("restore", "batch-size", func(v int) error { return (&BaseRestorePolicy{BatchSize: &v}).Validate() }),
		positive("restore", "tps", func(v int) error { return (&BaseRestorePolicy{Tps: &v}).Validate() }),
		positive("restore", "max-inflight", func(v int) error {
			return (&BaseRestorePolicy{MaxInflight: &v}).Validate()
		}),
		nonNegative("restore", "bandwidth", func(v int) error {
			return (&BaseRestorePolicy{Bandwidth: new(int64(v))}).Validate()
		}),
		positive("restore", "parallel", func(v int) error { return (&BaseRestorePolicy{Parallel: &v}).Validate() }),
		nonNegative("restore", "total-timeout", func(v int) error {
			return (&BaseRestorePolicy{TotalTimeout: new(int64(v))}).Validate()
		}),
		nonNegative("restore", "socket-timeout", func(v int) error {
			return (&BaseRestorePolicy{SocketTimeout: new(int64(v))}).Validate()
		}),
		nonNegative("restore", "extra-ttl", func(v int) error {
			return (&BaseRestorePolicy{ExtraTTL: new(int64(v))}).Validate()
		}),
		nonNegative("retry", "max-retries", func(v int) error { return (&RetryPolicy{MaxRetries: &v}).Validate() }),
		nonNegative("secret agent", "timeout", func(v int) error { return agent(v).validate() }),
		nonNegative("s3", "max-async-connections", func(v int) error { return s3(v).Validate() }),
	}

	for _, tt := range tests {
		for _, v := range []int{0, -1} {
			t.Run(fmt.Sprintf("%s %s %d", tt.name, tt.field, v), func(t *testing.T) {
				err := tt.validate(v)

				switch {
				case tt.positive:
					require.EqualError(t, err, fmt.Sprintf(
						`non-positive value validation error: %q %d invalid, should be positive number`, tt.field, v))
				case v < 0:
					require.EqualError(t, err, fmt.Sprintf(
						`negative value validation error: %q %d invalid, should not be negative number`, tt.field, v))
				default:
					require.NoError(t, err)
				}
			})
		}
	}
}

type rangeCheck struct {
	name     string
	field    string
	positive bool
	validate func(v int) error
}

func positive(name, field string, validate func(v int) error) rangeCheck {
	return rangeCheck{name: name, field: field, positive: true, validate: validate}
}

func nonNegative(name, field string, validate func(v int) error) rangeCheck {
	return rangeCheck{name: name, field: field, validate: validate}
}
