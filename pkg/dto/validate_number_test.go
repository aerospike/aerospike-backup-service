package dto

import (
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
