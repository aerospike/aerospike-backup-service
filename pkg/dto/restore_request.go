package dto

import (
	"fmt"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// RestoreRequest represents a restore operation request from custom storage
// @Description RestoreRequest represents a restore operation request.
type RestoreRequest struct {
	DestinationClusterConfig
	*SecretAgentConfig
	StorageConfig
	// Restore policy to use in the operation.
	Policy *RestorePolicy `json:"policy"`
	// Path to the data from storage root.
	// This path is relative to the storage `path`.
	// You can obtain this value by:
	// - Browsing the storage UI, or
	// - Reading the `key` field in the response from GET `v1/backups/full/{routine}`
	BackupDataPath Path `json:"backup-data-path" validate:"required"`
}

// RestoreTimestampRequest represents a request to restore the Aerospike database to a specific point in time.
// @Description RestoreTimestampRequest represents a request to restore the database to a specific time.
// `destination`, `source`, and `secret-agent` are optional overrides;
// omitted values are resolved from the referenced routine.
type RestoreTimestampRequest struct {
	DestinationClusterConfig
	*SecretAgentConfig
	StorageConfig
	// Restore policy to use in the operation.
	Policy *TimestampRestorePolicy `json:"policy,omitempty"`
	// Required epoch time (in millis) for recovery. The closest backup before the timestamp will be applied.
	Time int64 `json:"time" format:"int64" example:"1739538000000" validate:"required" minimum:"1000000000000"`
	// The backup routine name.
	Routine string `json:"routine" example:"daily" validate:"required"`
	// Disable reverse order of incremental backups optimisation.
	DisableReordering bool `json:"disable-reordering,omitempty" default:"false" extensions:"x-backup-mode=scan"`
}

// Validate validates the restore operation request.
func (r *RestoreRequest) Validate() error {
	if err := ValidateNoRedacted(r); err != nil {
		return err
	}
	if err := r.BackupDataPath.Validate(ValidationDefault); err != nil {
		return errValidationInvalidPath("backup-data-path", r.BackupDataPath, err)
	}
	if err := r.DestinationClusterConfig.Validate(ValidationDefault); err != nil {
		return err
	}
	if err := r.StorageConfig.Validate(ValidationDefault); err != nil {
		return err
	}
	//nolint:staticcheck // We want to explicitly call secret agent validation.
	if err := r.SecretAgentConfig.validate(); err != nil {
		return err
	}
	if err := r.Policy.Validate(); err != nil {
		return err
	}

	return nil
}

// Validate validates the restore operation request.
func (r *RestoreTimestampRequest) Validate() error {
	if err := ValidateNoRedacted(r); err != nil {
		return err
	}
	// Storage is an optional override; if omitted, it will be resolved from routine.
	if err := r.StorageConfig.Validate(ValidationAllowEmpty); err != nil {
		return err
	}
	// Destination is an optional override; if omitted, it will be resolved from routine.
	if err := r.DestinationClusterConfig.Validate(ValidationAllowEmpty); err != nil {
		return err
	}
	// Secret agent is an optional override; if omitted, it will be resolved from routine.
	//nolint:staticcheck // We want to explicitly call secret agent validation.
	if err := r.SecretAgentConfig.validate(); err != nil {
		return err
	}
	if err := r.Policy.Validate(); err != nil {
		return err
	}
	if r.Time == 0 {
		return errValidationEmptyField("time")
	}
	if r.Time < 0 {
		return errValidationNegative("time", r.Time)
	}
	if r.Time < 1_000_000_000_000 { // 13 digits for unix timestamp
		return fmt.Errorf("%w: restore timestamp must be in milliseconds", errValidation)
	}
	if r.Routine == "" {
		return errValidationEmptyField("routine")
	}

	// The routine names a folder under the storage path, and server restore sends that folder in
	// info commands, so it must be a name a configured routine could have.
	return validateRoutineName(r.Routine)
}

func (r *RestoreTimestampRequest) ToModel(config *model.Config) (*model.RestoreTimestampRequest, error) {
	secretAgent, err := r.SecretAgentConfig.ToModel(config)
	if err != nil {
		return nil, fmt.Errorf("invalid secret agent: %w", err)
	}

	// The routine names a field of this request, not the resource the request addresses, so a name
	// that does not resolve is a validation failure and not the model's not found: passing that
	// error on would report a restore of a mistyped routine as a missing endpoint. The lookup only
	// answers whether the routine is available to fall back on below.
	routine, routineErr := config.Routine(r.Routine)

	var cluster *model.AerospikeCluster
	if !r.DestinationClusterConfig.IsEmpty() {
		cluster, err = r.DestinationClusterConfig.ToModel(config)
		if err != nil {
			return nil, fmt.Errorf("invalid cluster: %w", err)
		}
	} else {
		if routineErr != nil {
			return nil, errValidationNotFound("routine", r.Routine)
		}
		cluster = routine.SourceCluster
	}

	var storage model.Storage
	if !r.StorageConfig.IsEmpty() {
		storage, err = r.StorageConfig.ToModel(config)
		if err != nil {
			return nil, fmt.Errorf("invalid storage: %w", err)
		}
	} else {
		if routineErr != nil {
			return nil, errValidationNotFound("routine", r.Routine)
		}
		storage = routine.Storage
	}
	if err := validateRestoreStorage(storage, config); err != nil {
		return nil, err
	}

	if secretAgent == nil && routineErr == nil {
		secretAgent = routine.SecretAgent // use routine's secret agent if not specified.
	}

	policy := r.Policy.ToModel()
	if err := validateEncryptionKeyAgent(policy.EncryptionPolicy, secretAgent); err != nil {
		return nil, err
	}
	if err := validateRestorePolicy(policy, config); err != nil {
		return nil, err
	}
	if err := r.validateDisableReordering(config); err != nil {
		return nil, err
	}

	return &model.RestoreTimestampRequest{
		DestinationCluster: *cluster,
		Policy:             *policy,
		SecretAgent:        secretAgent,
		Time:               time.UnixMilli(r.Time),
		RoutineName:        r.Routine,
		Storage:            storage,
		DisableReordering:  r.DisableReordering,
	}, nil
}

// validateDisableReordering rejects disable-reordering in the server backup mode: the server
// applies a chain in its own order.
func (r *RestoreTimestampRequest) validateDisableReordering(config *model.Config) error {
	if !config.IsServerBackupMode() {
		return nil
	}

	return rejectOptions("restore request", unsupportedInServerMode,
		option{"disable-reordering", r.DisableReordering})
}

func (r *RestoreRequest) ToModel(config *model.Config) (*model.RestoreRequest, error) {
	cluster, err := r.DestinationClusterConfig.ToModel(config)
	if err != nil {
		return nil, fmt.Errorf("invalid cluster: %w", err)
	}

	storage, err := r.StorageConfig.ToModel(config)
	if err != nil {
		return nil, fmt.Errorf("invalid storage: %w", err)
	}
	if err := validateRestoreStorage(storage, config); err != nil {
		return nil, err
	}
	if err := validateBackupKey(string(r.BackupDataPath), config); err != nil {
		return nil, err
	}

	secretAgent, err := r.SecretAgentConfig.ToModel(config)
	if err != nil {
		return nil, fmt.Errorf("invalid secret agent: %w", err)
	}

	policy := r.Policy.ToModel()
	if err := validateEncryptionKeyAgent(policy.EncryptionPolicy, secretAgent); err != nil {
		return nil, err
	}
	if err := validateRestorePolicy(policy, config); err != nil {
		return nil, err
	}

	return &model.RestoreRequest{
		DestinationCluster: *cluster,
		Policy:             *policy,
		SourceStorage:      storage,
		SecretAgent:        secretAgent,
		BackupDataPath:     string(r.BackupDataPath),
	}, nil
}

// DestinationClusterConfig aggregates the destination cluster configuration.
// It is intended to be embedded into DTOs that require Cluster configuration.
type DestinationClusterConfig struct {
	// The details of the Aerospike destination cluster.
	// Mutually exclusive with 'destination-name'.
	Cluster *AerospikeCluster `json:"destination,omitempty"`
	// Link to one of preconfigured clusters.
	// Mutually exclusive with 'destination'.
	Name string `json:"destination-name,omitempty" extensions:"x-nullable"`
}

func (c *DestinationClusterConfig) IsEmpty() bool {
	return c.Name == "" && c.Cluster == nil
}

func (c *DestinationClusterConfig) Validate(opts ValidationOptions) error {
	if c.Cluster == nil && c.Name == "" && !opts.Has(ValidationAllowEmpty) {
		return errValidationRequiredEither("destination", "destination-name")
	}
	if c.Cluster != nil && c.Name != "" {
		return errValidationMutuallyExclusive("destination", "destination-name")
	}
	if c.Cluster != nil {
		if err := c.Cluster.Validate(); err != nil {
			return err
		}
	}

	return nil
}

func (c *DestinationClusterConfig) ToModel(config *model.Config) (*model.AerospikeCluster, error) {
	if c.Cluster != nil {
		return c.Cluster.ToModel(config)
	}

	configCluster, exists := config.BackupConfigCopy().AerospikeClusters[c.Name]
	if !exists {
		return nil, errValidationNotFound("cluster", c.Name)
	}

	return configCluster, nil
}

// StorageConfig aggregates the storage configuration.
// It is intended to be embedded into DTOs that require Storage configuration.
type StorageConfig struct {
	// The details of the storage configuration.
	// Mutually exclusive with 'source-name'.
	Storage *Storage `json:"source,omitempty"`
	// Link to one of preconfigured storages.
	// Mutually exclusive with 'source'.
	Name string `json:"source-name,omitempty" extensions:"x-nullable"`
}

func (c *StorageConfig) IsEmpty() bool {
	return c.Name == "" && c.Storage == nil
}

func (c *StorageConfig) Validate(opts ValidationOptions) error {
	if c.Storage == nil && c.Name == "" && !opts.Has(ValidationAllowEmpty) {
		return errValidationRequiredEither("source", "source-name")
	}
	if c.Storage != nil && c.Name != "" {
		return errValidationMutuallyExclusive("source", "source-name")
	}
	if c.Storage != nil {
		if err := c.Storage.Validate(); err != nil {
			return err
		}
	}

	return nil
}

func (c *StorageConfig) ToModel(config *model.Config) (model.Storage, error) {
	if c.Storage != nil {
		return c.Storage.ToModel(config)
	}

	configStorage, exists := config.BackupConfigCopy().Storage[c.Name]
	if !exists {
		return nil, errValidationNotFound("storage", c.Name)
	}
	return configStorage, nil
}
