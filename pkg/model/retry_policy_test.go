package model

import (
	"fmt"
	"testing"
	"time"

	as "github.com/aerospike/aerospike-client-go/v8"
	"github.com/aerospike/aerospike-client-go/v8/types"
	"github.com/aerospike/backup-go/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetryPolicy_Getters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		policy         *RetryPolicy
		wantTimeoutMs  *int
		wantMultiplier float64
		wantMaxRetries *int
	}{
		{
			name: "every setting",
			policy: &RetryPolicy{
				BaseTimeout: new(1500 * time.Millisecond),
				Multiplier:  new(2.0),
				MaxRetries:  new(0),
			},
			wantTimeoutMs: new(1500), wantMultiplier: 2, wantMaxRetries: new(0),
		},
		{name: "no setting", policy: &RetryPolicy{}},
		{name: "no policy"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.wantTimeoutMs, tt.policy.BaseTimeoutMsOrNil())
			assert.InDelta(t, tt.wantMultiplier, tt.policy.MultiplierOrZero(), 0)
			assert.Equal(t, tt.wantMaxRetries, tt.policy.MaxRetriesOrNil())
		})
	}
}

// Every policy ABS builds stops on a failure known to repeat and retries one that may pass.
func TestRetryPolicy_ShouldRetry(t *testing.T) {
	t.Parallel()

	failure := func(code types.ResultCode) error {
		return fmt.Errorf("failed to read record: %w", &as.AerospikeError{ResultCode: code})
	}

	tests := []struct {
		name   string
		policy *models.RetryPolicy
	}{
		{name: "backup without a policy", policy: (*RetryPolicy)(nil).Backup()},
		{name: "restore without a setting", policy: (&RetryPolicy{}).Restore()},
		{name: "info", policy: InfoRetryPolicy},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tt.policy.ShouldRetry)
			assert.False(t, tt.policy.ShouldRetry(failure(types.PARAMETER_ERROR)))
			assert.True(t, tt.policy.ShouldRetry(failure(types.TIMEOUT)))
			assert.True(t, tt.policy.ShouldRetry(failure(types.INVALID_NAMESPACE)))
		})
	}
}
