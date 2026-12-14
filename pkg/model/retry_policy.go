package model

import (
	"time"

	"github.com/aerospike/backup-go/models"
	"github.com/aerospike/backup-go/retry"
)

// RetryPolicy defines the configuration for retry attempts in case of failures.
type RetryPolicy struct {
	// BaseTimeout is the initial delay to wait before the first retry attempt.
	// If nil, the default delay is used.
	BaseTimeout *time.Duration

	// Multiplier is used to increase the delay between subsequent retry attempts.
	// If nil, default multiplier will be used.
	// Must be >= 1.0 (for fixed or exponential backoff).
	Multiplier *float64

	// MaxRetries is the maximum number of retry attempts that will be made.
	// If nil, the default number is used; 0 disables retries.
	MaxRetries *int
}

// Restore Retry policy used for write operations on restore.
func (policy *RetryPolicy) Restore() *models.RetryPolicy {
	return policy.toLibraryModels(defaultConfig.restorePolicy.RetryPolicy)
}

// Backup Retry policy used for backup operation, for each NS.
func (policy *RetryPolicy) Backup() *models.RetryPolicy {
	return policy.toLibraryModels(defaultConfig.backupPolicy.RetryPolicy)
}

func (policy *RetryPolicy) toLibraryModels(defaults *RetryPolicy) *models.RetryPolicy {
	timeout := *defaults.BaseTimeout
	if policy != nil && policy.BaseTimeout != nil {
		timeout = *policy.BaseTimeout
	}

	multiplier := *defaults.Multiplier
	if policy != nil && policy.Multiplier != nil {
		multiplier = *policy.Multiplier
	}

	maxRetries := uint(*defaults.MaxRetries)
	if policy != nil && policy.MaxRetries != nil {
		maxRetries = uint(*policy.MaxRetries)
	}

	return models.NewRetryPolicy(timeout, multiplier, maxRetries, retry.Aerospike)
}

// BaseTimeoutMsOrNil returns the base timeout in milliseconds, or nil if the policy sets none.
func (policy *RetryPolicy) BaseTimeoutMsOrNil() *int {
	if policy == nil || policy.BaseTimeout == nil {
		return nil
	}

	return new(int(policy.BaseTimeout.Milliseconds()))
}

// MultiplierOrZero returns the multiplier, or zero if the policy sets none.
func (policy *RetryPolicy) MultiplierOrZero() float64 {
	if policy == nil || policy.Multiplier == nil {
		return 0
	}

	return *policy.Multiplier
}

// MaxRetriesOrNil returns the maximum number of retries, or nil if the policy sets none.
func (policy *RetryPolicy) MaxRetriesOrNil() *int {
	if policy == nil {
		return nil
	}

	return policy.MaxRetries
}
