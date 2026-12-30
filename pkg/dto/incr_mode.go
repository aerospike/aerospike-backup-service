package dto

import (
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// IncrMode represents the mode for incremental backups.
// @Description IncrMode represents the mode for incremental backups.
type IncrMode string

const (
	// IncrModeDifferential is the default mode. It backs up data since the last successful backup (full or incremental).
	IncrModeDifferential IncrMode = "differential"
	// IncrModeCumulative backs up data since the last successful full backup.
	IncrModeCumulative IncrMode = "cumulative"
)

var incrModes = []IncrMode{IncrModeDifferential, IncrModeCumulative}

// Validate checks that the incremental mode is supported.
func (m IncrMode) Validate() error {
	return validateEnum("incr-mode", m, incrModes)
}

// ToModel converts the DTO incremental mode to the model type.
func (m IncrMode) ToModel() model.IncrMode {
	c, _ := canonicalEnum(m, incrModes)
	return model.IncrMode(c)
}

// NewIncrModeFromModel creates a DTO incremental mode from the model type.
func NewIncrModeFromModel(m model.IncrMode) IncrMode {
	return IncrMode(m)
}
