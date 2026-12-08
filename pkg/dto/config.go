package dto

import (
	"cmp"
	"fmt"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/cron"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/ptr"
)

// Config represents the service configuration file.
//
// Every entity name - the key of a cluster, storage, policy, secret agent or routine - must be
// a single path segment: a routine's name is the folder its backups live in under the storage
// root, so a name may not be "." or "..", may not contain "/" or "\\" or a NUL byte, and may
// not start with "~".
//
// @Description Config represents the service configuration file.
//
//nolint:lll
type Config struct {
	// ServiceConfig contains general service settings.
	ServiceConfig ServiceConfig `yaml:"service,omitempty" json:"service,omitzero"`
	// AerospikeClusters is a map of Aerospike clusters that can be used by backup routines.
	AerospikeClusters map[string]*AerospikeCluster `yaml:"aerospike-clusters,omitempty" json:"aerospike-clusters,omitempty"`
	// Storage is a map of storages that can be used by backup routines.
	Storage map[string]*Storage `yaml:"storage,omitempty" json:"storage,omitempty"`
	// BackupPolicies is a map of backup policies that can be used by backup routines.
	BackupPolicies map[string]*BackupPolicy `yaml:"backup-policies,omitempty" json:"backup-policies,omitempty"`
	// SecretAgents is a map of secret agents used by backup routines (for encryption keys), clusters (for credentials), and storage (for authentication).
	SecretAgents map[string]*SecretAgent `yaml:"secret-agents,omitempty" json:"secret-agents,omitempty"`
	// BackupRoutines is a map of backup routines.
	BackupRoutines map[RoutineName]*BackupRoutine `yaml:"backup-routines,omitempty" json:"backup-routines,omitempty"`
}

func NewConfigFromModel(m *model.Config) *Config {
	if m == nil {
		return nil
	}

	config := &Config{}
	config.fromModel(m)
	return config
}

func (c *Config) fromModel(m *model.Config) {
	c.ServiceConfig.fromModel(&m.ServiceConfig)
	backupConfig := m.BackupConfigCopy()
	if c.ServiceConfig.ServerHTTPS != nil {
		c.ServiceConfig.ServerHTTPS.SecretAgentConfig = ResolveSecretAgentFromModel(
			m.ServiceConfig.ServerHTTPS.SecretAgent, backupConfig,
		)
	}

	c.AerospikeClusters = make(map[string]*AerospikeCluster)
	for name, a := range backupConfig.AerospikeClusters {
		c.AerospikeClusters[name] = NewClusterFromModel(a, backupConfig)
	}

	c.Storage = make(map[string]*Storage)
	for name, s := range backupConfig.Storage {
		c.Storage[name] = NewStorageFromModel(s, backupConfig)
	}

	c.BackupPolicies = make(map[string]*BackupPolicy)
	for name, p := range backupConfig.BackupPolicies {
		c.BackupPolicies[name] = NewBackupPolicyFromModel(p)
	}

	c.BackupRoutines = make(map[RoutineName]*BackupRoutine)
	for name, r := range backupConfig.BackupRoutines {
		c.BackupRoutines[RoutineName(name)] = NewRoutineFromModel(r, m)
	}

	c.SecretAgents = make(map[string]*SecretAgent)
	for name, s := range backupConfig.SecretAgents {
		c.SecretAgents[name] = newSecretAgentFromModel(s)
	}
}

// Validate validates the configuration.
//
//nolint:gocognit
func (c *Config) Validate() error {
	if err := ValidateNoRedacted(c); err != nil {
		return err
	}

	for name, routine := range c.BackupRoutines {
		if err := name.Validate(); err != nil {
			return err
		}
		if err := routine.Validate(); err != nil {
			return fmt.Errorf("backup routine '%s' validation error: %w", name, err)
		}
	}

	for name, storage := range c.Storage {
		if err := validateEntityName("storage name", name); err != nil {
			return err
		}
		if err := storage.Validate(); err != nil {
			return fmt.Errorf("storage '%s' validation error: %w", name, err)
		}
	}

	for name, cluster := range c.AerospikeClusters {
		if err := validateEntityName("cluster name", name); err != nil {
			return err
		}
		if err := cluster.Validate(); err != nil {
			return fmt.Errorf("cluster '%s' validation error: %w", name, err)
		}
	}

	for name, policy := range c.BackupPolicies {
		if err := validateEntityName("policy name", name); err != nil {
			return err
		}
		if err := policy.Validate(); err != nil {
			return fmt.Errorf("policy '%s' validation error: %w", name, err)
		}
	}

	for name, agent := range c.SecretAgents {
		if err := validateEntityName("secret agent name", name); err != nil {
			return err
		}
		if agent == nil {
			return fmt.Errorf("secret agent '%s' validation error: secret agent is not specified", name)
		}
		if err := agent.validate(); err != nil {
			return fmt.Errorf("secret agent '%s' validation error: %w", name, err)
		}
	}

	if err := c.ServiceConfig.Validate(); err != nil {
		return fmt.Errorf("service validation error: %w", err)
	}

	return c.validateBackupMode()
}

// validateBackupMode checks the routines, policies and storage against the service's backup mode.
func (c *Config) validateBackupMode() error {
	if c.ServiceConfig.Backup == nil || c.ServiceConfig.Backup.BackupMode.ToModel() != model.BackupModeServer {
		return c.validateScanMode()
	}

	return c.validateServerMode()
}

// validateScanMode checks that in the scan backup mode no policy sets an option of the server
// backup mode.
func (c *Config) validateScanMode() error {
	for name, policy := range c.BackupPolicies {
		if policy == nil { // an empty policy sets nothing.
			continue
		}
		if err := rejectOptions(fmt.Sprintf("policy '%s'", name), onlyInServerMode,
			option{"consistency", policy.Consistency.ToModel() != ""},
		); err != nil {
			return err
		}
	}

	return nil
}

// validateServerMode checks that in the server backup mode every routine backs up to S3 storage,
// the only storage the server writes to, and that no routine, cluster, policy or S3 storage sets
// an option the server has no equivalent for.
func (c *Config) validateServerMode() error {
	for name, routine := range c.BackupRoutines {
		if storage, ok := c.Storage[routine.Storage]; ok && storage.S3Storage == nil {
			return fmt.Errorf("backup routine '%s' validation error: %w: storage %q is not S3 storage, "+
				"which backup-mode %q requires", name, errInvalidValue, routine.Storage, model.BackupModeServer)
		}
		if err := rejectOptions(fmt.Sprintf("backup routine '%s'", name), unsupportedInServerMode,
			option{"rack-list", len(routine.RackList) > 0},
			option{"partition-list", routine.PartitionList != ""},
			option{"node-list", len(routine.NodeList) > 0},
		); err != nil {
			return err
		}
		policy := cmp.Or(c.BackupPolicies[routine.BackupPolicy], &BackupPolicy{})
		if err := validateServerChain(routine, policy); err != nil {
			return fmt.Errorf("backup routine '%s' validation error: %w", name, err)
		}
	}

	if err := c.validateServerClusters(); err != nil {
		return err
	}

	// The server writes the backups, so only the S3 options it receives apply. ABS's own S3 client
	// still uses the credentials and max-async-connections to list, read and delete backups.
	for name, storage := range c.Storage {
		if storage.S3Storage == nil {
			continue
		}
		if err := rejectOptions(fmt.Sprintf("storage '%s'", name), unsupportedInServerMode,
			option{"storage-class", storage.S3Storage.StorageClass != nil},
			option{"min-part-size", storage.S3Storage.MinPartSize != nil},
		); err != nil {
			return err
		}
	}

	for name, policy := range c.BackupPolicies {
		if policy == nil { // an empty policy sets nothing.
			continue
		}
		if err := rejectOptions(fmt.Sprintf("policy '%s'", name), unsupportedInServerMode,
			option{"bandwidth", policy.Bandwidth != nil},
			option{"encryption", encrypts(policy.EncryptionPolicy.ToModel())},
			option{"compression", compresses(policy.CompressionPolicy.ToModel())},
			option{"no-records", ptr.ValueOrZero(policy.NoRecords)},
			option{"compact", ptr.ValueOrZero(policy.Compact)},
			option{"sealed", ptr.ValueOrZero(policy.Sealed)},
			option{"file-limit", policy.FileLimit != nil},
			option{"max-concurrent-nodes", policy.MaxConcurrentNodes != nil},
			option{"retry-policy", policy.RetryPolicy != nil},
			option{"socket-timeout", policy.SocketTimeout != nil},
			option{"total-timeout", policy.TotalTimeout != nil},
			option{"use-scan-compression", ptr.ValueOrZero(policy.UseCompression)},
		); err != nil {
			return err
		}
		if err := validateServerRate(policy); err != nil {
			return fmt.Errorf("policy '%s' validation error: %w", name, err)
		}
	}

	return nil
}

// validateServerClusters rejects the cluster options that steer ABS's own scans: in the server
// backup mode the server reads the records, so they have no effect.
func (c *Config) validateServerClusters() error {
	for name, cluster := range c.AerospikeClusters {
		if err := rejectOptions(fmt.Sprintf("cluster '%s'", name), unsupportedInServerMode,
			option{"max-parallel-scans", cluster.MaxParallelScans != nil},
			option{"prefer-racks", len(cluster.PreferRacks) > 0},
		); err != nil {
			return err
		}
	}

	return nil
}

// chainCheckCycles is how many full backup intervals validateServerChain checks, so that a
// schedule whose intervals differ in length, such as a monthly one, is checked at its longest.
const chainCheckCycles = 12

// validateServerChain checks that a server restore can apply every backup made between two full
// backups: the server restores at most model.MaxServerRestoreChain backups in one job.
func validateServerChain(routine *BackupRoutine, policy *BackupPolicy) error {
	if routine.IncrIntervalCron == "" {
		return nil
	}

	// A cumulative policy restores the full backup and one incremental only.
	if policy.IncrMode.ToModel() == model.IncrModeCumulative {
		return nil
	}

	// A fuzzy policy restores each backup in a job of its own.
	if policy.Consistency.ToModel() == model.BackupConsistencyFuzzy {
		return nil
	}

	// Only the lengths of the intervals matter, so UTC will do.
	full := cron.NewSchedule(routine.IntervalCron, time.UTC)
	incr := cron.NewSchedule(routine.IncrIntervalCron, time.UTC)

	start := time.Now()
	for range chainCheckCycles {
		end, err := full.NextFireTime(start)
		if err != nil { // the full backups stop: no interval is left to check.
			return nil //nolint:nilerr // the schedule was validated; it only ends.
		}

		if incr.FireCount(start, end, model.MaxServerRestoreChain) == model.MaxServerRestoreChain {
			return fmt.Errorf("%w: incr-interval-cron %q runs more than %d incremental backups between "+
				"two full backups of interval-cron %q, while a server restore job applies at most %d backups; "+
				"run full backups more often, incremental ones less often, or set incr-mode %q",
				errInvalidValue, routine.IncrIntervalCron, model.MaxServerRestoreChain-1,
				routine.IntervalCron, model.MaxServerRestoreChain, IncrModeCumulative)
		}

		start = end
	}

	return nil
}

// serverMinRecordsPerSecondPerThread is the lowest backup rate the server takes per scan thread.
const serverMinRecordsPerSecondPerThread = 5

// validateServerRate checks that a server backup's rate limit is one the server takes: none, or
// at least serverMinRecordsPerSecondPerThread per scan thread. The server refuses any other rate
// when the job starts. When parallel is not set, the server chooses the number of scan threads,
// so the rate cannot be checked.
func validateServerRate(policy *BackupPolicy) error {
	rate := ptr.ValueOrZero(policy.RecordsPerSecond)
	minRate := serverMinRecordsPerSecondPerThread * ptr.ValueOrZero(policy.Parallel)
	if rate == 0 || rate >= minRate {
		return nil
	}

	return fmt.Errorf("%w: records-per-second %d is below %d, the lowest rate the server takes for parallel %d",
		errInvalidValue, rate, minRate, ptr.ValueOrZero(policy.Parallel))
}

func (c *Config) ToModel() (*model.Config, error) {
	config := c.ServiceConfig
	modelConfig := model.NewConfig()
	modelConfig.ServiceConfig = *config.ToModel()

	for k, v := range c.SecretAgents {
		if err := modelConfig.AddSecretAgent(k, v.ToModel()); err != nil {
			return nil, err
		}
	}
	if err := c.ServiceConfig.ServerHTTPS.resolveSecretAgent(modelConfig); err != nil {
		return nil, err
	}

	// storage must be added after secret agents.
	for k, v := range c.Storage {
		toModel, err := v.ToModel(modelConfig)
		if err != nil {
			return nil, fmt.Errorf("invalid storage %q: %w", k, err)
		}
		if err := modelConfig.AddStorage(k, toModel); err != nil {
			return nil, err
		}
	}

	for k, v := range c.BackupPolicies {
		if err := modelConfig.AddPolicy(k, v.ToModel()); err != nil {
			return nil, err
		}
	}

	// clusters must be added after secret agents.
	for k, v := range c.AerospikeClusters {
		toModel, err := v.ToModel(modelConfig)
		if err != nil {
			return nil, fmt.Errorf("invalid cluster %q: %w", k, err)
		}

		if err := modelConfig.AddCluster(k, toModel); err != nil {
			return nil, err
		}
	}

	backupConfig := modelConfig.BackupConfigCopy()
	serviceTimezone := modelConfig.ServiceConfig.GetBackupCommonOrDefault().Timezone
	// routines must be added after storage, secret agents and policies.
	for k, v := range c.BackupRoutines {
		toModel, err := v.ToModel(backupConfig, string(k), serviceTimezone)
		if err != nil {
			return nil, fmt.Errorf("invalid backup routine %q: %w", k, err)
		}

		if err := modelConfig.AddRoutine(toModel); err != nil {
			return nil, err
		}
	}

	return modelConfig, nil
}

// The Add, Update, Delete and SetRoutineDisabled methods below mutate the configuration in place
// and return the names of the routines the change invalidates, so callers can reschedule them.
// A name that does not resolve yields model.ErrNotFound, a name that is already taken
// model.ErrAlreadyExists, and an entity a routine still references model.ErrInUse.

func (c *Config) AddRoutine(name string, routine *BackupRoutine) ([]string, error) {
	if _, exists := c.BackupRoutines[RoutineName(name)]; exists {
		return nil, model.AlreadyExists("routine", name)
	}
	c.BackupRoutines[RoutineName(name)] = routine

	return []string{name}, nil
}

func (c *Config) UpdateRoutine(name string, routine *BackupRoutine) ([]string, error) {
	if _, exists := c.BackupRoutines[RoutineName(name)]; !exists {
		return nil, model.NotFound("routine", name)
	}
	c.BackupRoutines[RoutineName(name)] = routine

	return []string{name}, nil
}

func (c *Config) DeleteRoutine(name string) ([]string, error) {
	if _, exists := c.BackupRoutines[RoutineName(name)]; !exists {
		return nil, model.NotFound("routine", name)
	}
	delete(c.BackupRoutines, RoutineName(name))

	return []string{name}, nil
}

func (c *Config) SetRoutineDisabled(name string, disabled bool) ([]string, error) {
	routine, exists := c.BackupRoutines[RoutineName(name)]
	if !exists {
		return nil, model.NotFound("routine", name)
	}
	routine.Disabled = disabled

	return []string{name}, nil
}

func (c *Config) AddStorage(name string, storage *Storage) ([]string, error) {
	if _, exists := c.Storage[name]; exists {
		return nil, model.AlreadyExists("storage", name)
	}
	c.Storage[name] = storage

	return nil, nil
}

func (c *Config) UpdateStorage(name string, storage *Storage) ([]string, error) {
	if _, exists := c.Storage[name]; !exists {
		return nil, model.NotFound("storage", name)
	}
	c.Storage[name] = storage

	return c.routinesUsingStorage(name), nil
}

func (c *Config) DeleteStorage(name string) ([]string, error) {
	if _, exists := c.Storage[name]; !exists {
		return nil, model.NotFound("storage", name)
	}
	if routines := c.routinesUsingStorage(name); len(routines) > 0 {
		return nil, model.InUse("storage", name, fmt.Sprintf("it is used in routine %q", routines[0]))
	}
	delete(c.Storage, name)

	return nil, nil
}

func (c *Config) AddCluster(name string, cluster *AerospikeCluster) ([]string, error) {
	if _, exists := c.AerospikeClusters[name]; exists {
		return nil, model.AlreadyExists("cluster", name)
	}
	c.AerospikeClusters[name] = cluster

	return nil, nil
}

func (c *Config) UpdateCluster(name string, cluster *AerospikeCluster) ([]string, error) {
	if _, exists := c.AerospikeClusters[name]; !exists {
		return nil, model.NotFound("cluster", name)
	}
	c.AerospikeClusters[name] = cluster

	return c.routinesUsingCluster(name), nil
}

func (c *Config) DeleteCluster(name string) ([]string, error) {
	if _, exists := c.AerospikeClusters[name]; !exists {
		return nil, model.NotFound("cluster", name)
	}
	if routines := c.routinesUsingCluster(name); len(routines) > 0 {
		return nil, model.InUse("cluster", name, fmt.Sprintf("it is used in routine %q", routines[0]))
	}
	delete(c.AerospikeClusters, name)

	return nil, nil
}

func (c *Config) AddPolicy(name string, policy *BackupPolicy) ([]string, error) {
	if _, exists := c.BackupPolicies[name]; exists {
		return nil, model.AlreadyExists("policy", name)
	}
	c.BackupPolicies[name] = policy

	return nil, nil
}

func (c *Config) UpdatePolicy(name string, policy *BackupPolicy) ([]string, error) {
	if _, exists := c.BackupPolicies[name]; !exists {
		return nil, model.NotFound("policy", name)
	}
	c.BackupPolicies[name] = policy

	return c.routinesUsingPolicy(name), nil
}

func (c *Config) DeletePolicy(name string) ([]string, error) {
	if _, exists := c.BackupPolicies[name]; !exists {
		return nil, model.NotFound("policy", name)
	}
	if routines := c.routinesUsingPolicy(name); len(routines) > 0 {
		return nil, model.InUse("policy", name, fmt.Sprintf("it is used in routine %q", routines[0]))
	}
	delete(c.BackupPolicies, name)

	return nil, nil
}

func (c *Config) routinesUsingStorage(name string) []string {
	return c.routineNames(func(r *BackupRoutine) bool { return r.Storage == name })
}

func (c *Config) routinesUsingCluster(name string) []string {
	return c.routineNames(func(r *BackupRoutine) bool { return r.SourceCluster == name })
}

func (c *Config) routinesUsingPolicy(name string) []string {
	return c.routineNames(func(r *BackupRoutine) bool { return r.BackupPolicy == name })
}

// RoutineNames returns the name of every routine, as the plain strings the model carries.
func (c *Config) RoutineNames() []string {
	return c.routineNames(func(*BackupRoutine) bool { return true })
}

func (c *Config) routineNames(match func(*BackupRoutine) bool) []string {
	var names []string
	for name, routine := range c.BackupRoutines {
		if match(routine) {
			names = append(names, string(name))
		}
	}

	return names
}
