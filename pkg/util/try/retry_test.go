package try

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	as "github.com/aerospike/aerospike-client-go/v8"
	"github.com/aerospike/aerospike-client-go/v8/types"
	"github.com/aerospike/backup-go"
	"github.com/aerospike/backup-go/models"
	"github.com/stretchr/testify/require"
)

// asFailure builds a failure shaped the way backup-go reports one from the Aerospike client:
// the class marks where it came from, and the client's own error stays in the chain.
func asFailure(code types.ResultCode) error {
	return fmt.Errorf("%w: failed to read record: %w",
		backup.ErrAerospike, &as.AerospikeError{ResultCode: code})
}

var testRetryPolicy = models.RetryPolicy{
	MaxRetries:  2,
	BaseTimeout: 100 * time.Millisecond,
	Multiplier:  1,
}

func Test_timer(t *testing.T) {
	counterLock := sync.Mutex{}
	retryCounter := 2
	err := Retry(t.Context(), testRetryPolicy, slog.Default(), func() error {
		counterLock.Lock()
		defer counterLock.Unlock()
		if retryCounter > 0 {
			retryCounter--
			return errors.New("mock error")
		}
		return nil
	}, func() {})
	require.NoError(t, err)

	counterLock.Lock()
	defer counterLock.Unlock()
	require.Equal(t, 0, retryCounter)
}

func Test_timer_expires(t *testing.T) {
	counterLock := sync.Mutex{}
	retryCounter := 0
	const attempts = 3
	_ = Retry(t.Context(), testRetryPolicy, slog.Default(), func() error {
		counterLock.Lock()
		defer counterLock.Unlock()
		retryCounter++
		return errors.New("mock error")
	}, func() {})

	counterLock.Lock()
	defer counterLock.Unlock()
	require.Equal(t, attempts, retryCounter)
}

func Test_timerRunTwice(t *testing.T) {
	counterLock := sync.Mutex{}
	retryCounter := 3
	f := func() error {
		counterLock.Lock()
		defer counterLock.Unlock()
		if retryCounter > 0 {
			retryCounter--
			return errors.New("mock error")
		}
		return nil
	}
	_ = Retry(t.Context(), testRetryPolicy, slog.Default(), f, func() {})
	_ = Retry(t.Context(), testRetryPolicy, slog.Default(), f, func() {})

	counterLock.Lock()
	defer counterLock.Unlock()
	require.Equal(t, 0, retryCounter)
}

func Test_retry_attempts_expected_count(t *testing.T) {
	attempts := 0
	expectedAttempts := 3 // MaxRetries=2 + 1 initial attempt

	err := Retry(t.Context(), testRetryPolicy, slog.Default(), func() error {
		attempts++
		return errors.New("still failing")
	}, func() {})

	require.Error(t, err)
	require.Equal(t, expectedAttempts, attempts, "Function was not retried the expected number of times")
}

func Test_retry_stops_on_a_failure_ShouldRetry_rules_out(t *testing.T) {
	attempts := 0
	onRetryCalls := 0

	policy := models.RetryPolicy{
		MaxRetries:  5,
		BaseTimeout: time.Millisecond,
		Multiplier:  1,
		ShouldRetry: func(error) bool { return false },
	}

	err := Retry(t.Context(), policy, slog.Default(), func() error {
		attempts++
		return asFailure(types.PARAMETER_ERROR)
	}, func() { onRetryCalls++ })

	require.Error(t, err)
	require.Equal(t, 1, attempts, "should attempt only once for non-retryable error")
	require.Equal(t, 0, onRetryCalls, "onRetry should not be called for non-retryable error")
}

func Test_retry_without_ShouldRetry_retries_every_failure(t *testing.T) {
	attempts := 0

	err := Retry(t.Context(), testRetryPolicy, slog.Default(), func() error {
		attempts++
		return asFailure(types.PARAMETER_ERROR)
	}, func() {})

	require.Error(t, err)
	require.Equal(t, int(testRetryPolicy.MaxRetries)+1, attempts)
}

func Test_canceled_context_interrupts_backoff(t *testing.T) {
	policy := models.RetryPolicy{
		MaxRetries:  5,
		BaseTimeout: time.Minute,
		Multiplier:  1,
	}
	ctx, cancel := context.WithCancel(t.Context())
	attempts := 0
	start := time.Now()

	err := Retry(ctx, policy, slog.Default(), func() error {
		attempts++
		cancel()
		return errors.New("mock error")
	}, func() {})

	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "mock error")
	require.Equal(t, 1, attempts, "no attempt should follow a canceled context")
	require.Less(t, time.Since(start), policy.BaseTimeout, "back-off outlived the context")
}

func Test_own_cancellation_error_is_retried(t *testing.T) {
	attempts := 0

	err := Retry(t.Context(), testRetryPolicy, slog.Default(), func() error {
		attempts++
		// The operation canceled itself; the caller's context is still live.
		return fmt.Errorf("pipeline stopped: %w", context.Canceled)
	}, func() {})

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, int(testRetryPolicy.MaxRetries)+1, attempts,
		"a Canceled error from f alone must not stop the loop")
}

func Test_canceled_context_stops_before_next_attempt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	attempts := 0

	err := Retry(ctx, testRetryPolicy, slog.Default(), func() error {
		attempts++
		cancel()
		return fmt.Errorf("wait: %w", context.Canceled)
	}, func() {})

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, attempts, "no attempt should follow a canceled context")
	require.Equal(t, 1, strings.Count(err.Error(), context.Canceled.Error()),
		"a failure that already carries the context error is not joined with it again")
}
