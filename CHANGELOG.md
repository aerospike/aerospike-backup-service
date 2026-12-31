# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/).

Entries below `v3.0.0` predate this file; see the
[Migration Guide](https://github.com/aerospike/aerospike-backup-service/releases) release notes for that history.
Detailed upgrade instructions (breaking changes and how to adapt existing configuration) live in
[docs/migration.md](docs/migration.md); this file is the changelog, that one is the upgrade guide.

## [3.8.1] - 2026-12-31

### Fixed

- With `with-cluster-configuration`, a full backup stores the configuration of Aerospike 8.1.2, 8.2.0 and 8.2.1 nodes.
  It was missing from the backup, with `unsupported version` in the log.
- The configuration stored by `with-cluster-configuration` no longer contains `mrt-duration 0` for namespaces without
  strong consistency. The server refused to start with that file until the line was removed.

## [3.8.0] - 2026-12-30

Built on [backup-go v0.14.0](https://github.com/aerospike/backup-go/releases/tag/v0.14.0) and Go 1.26.

### Added

- **Preview:** server-side backup and restore. With `service.backup.backup-mode: server`, the Aerospike server writes
  backups to S3 storage and restores them itself, one job per namespace. The default, `scan`, works as before. The
  feature requires Aerospike Database 8.2.1 Enterprise Edition or later, is meant for evaluation rather than production
  use, and may change.
  - The mode applies to the whole service, and changing it requires a restart. Only S3 storage is supported, and
    options the server has no equivalent for, such as encryption and compression, are rejected.
  - `consistency` on the backup policy selects a `strict` (default), `best-effort` or `fuzzy` backup.
  - `mode` on the restore policy is required in server mode. `strict` clears the namespace, closes it to clients and
    loads the backup; `fuzzy` writes into the live namespace.
  - `filter-exp` on the restore policy restores only the matching records. A `fuzzy` restore also takes
    `max-inflight`, `ignore-record-error` and `apply-metadata-last`.
  - `GET /v1/backups/currentBackup/{name}` reports the server's jobs in `server-jobs`, `last-full-jobs` and
    `last-incremental-jobs`.
  - Server jobs that are under way continue when the service stops; see
    [what stopping ABS does to a backup and to a restore](docs/architecture.md#request-lifecycle).
- Backup and restore of the vector data type (Aerospike 8.2.1 and later). Backups of a cluster that supports vectors,
  whether or not it stores any, cannot be restored by earlier versions of the service.
- `TLSv1.3` in the `tls.protocols` of a cluster, alone or together with `TLSv1.2`. Leaving the field empty still
  negotiates TLS 1.3 and falls back to TLS 1.2.

### Changed

- **Breaking:** `use-services-alternate: true` requires an alternate address on every node of the cluster. The service
  now uses aerospike-client-go v8.11.0, which refuses a node without one, so backups and restores that worked before can
  fail with `ALTERNATE_ADDRESS_MISSING`. See the [migration guide](docs/migration.md#v37---v38).
- **Breaking:** a `crl-file` that contains a delta CRL is refused, and the service does not start with one. Previously
  the delta could take the place of its base CRL, so a certificate revoked in the base was accepted. Only full CRLs are
  supported. See the [migration guide](docs/migration.md#v37---v38).
- **Breaking:** these values are now rejected when the configuration is loaded or a restore is requested, so a
  configuration file that contains one no longer loads:
  - a `conn-timeout` of a cluster or a `timeout` of a secret agent that is not positive. Scheduled backups used the
    default in place of `0`;
  - a `partition-list` with spaces, signs or leading zeros, which failed every backup of the routine;
  - set names over 63 bytes, bin names over 15 bytes, and separators such as `;` and `|` in set, bin and routine names
    or in S3 settings.

  See the [migration guide](docs/migration.md#v37---v38).
- **Breaking:** an IPv6 `address` of the HTTP or HTTPS listener is given without brackets, such as `::1`. The service
  does not start with a bracketed one, such as `[::1]`, which was the only form that worked before. See the
  [migration guide](docs/migration.md#v37---v38).
- Backups and restores stop retrying on errors that are certain to repeat, such as a missing role or a record that is
  too big, instead of using up every attempt.
- In the Docker image, the service binary is owned by root, so the service user cannot overwrite it.

### Fixed

- Scheduled and on-demand backups ignored settings explicitly set to `0` or `false`, such as `socket-timeout: 0` or
  `file-limit: 0`, and used the defaults instead.
- A restore without `total-timeout` used a 1-second limit instead of the documented default of no limit. On slow
  connections, records that had been restored could be counted as `fresher-records` instead of `inserted-records`.
- The `max-retries` of a restore counted the first attempt, so a restore made one retry fewer than configured.
- A restore with batch writes fails when the server rejects a record, instead of silently skipping the record.
- A routine that `PUT /v1/config` or `POST /v1/config/apply` dropped or renamed is unscheduled.
- A failed read of a routine's backup history no longer holds back its incremental backups until the next full backup.
- `POST /v1/restore/timestamp` rejects a `routine` such as `x/../daily`, which could address another folder of the
  storage.
- Backups of a routine whose name starts with a dot could not be listed or restored when the storage had no path.
- An unreachable cluster no longer delays service startup or configuration requests while its namespaces are checked.
- A restore could miss that a backup was running on the same cluster when the two configurations were equal and set
  `conn-timeout`, `use-services-alternate` or `max-parallel-scans`.
- A wrong password for a legacy encrypted private key is always reported as a wrong password.

## [3.7.1] - 2026-10-05

Built on [backup-go v0.13.0](https://github.com/aerospike/backup-go/releases/tag/v0.13.0) and Go 1.26.

### Changed

- **Breaking (Helm):** the chart moves to 3.0.1 (from 2.1.0) because of changes that can affect an existing
  values file. See [Upgrading from chart 2.1.0](helm/aerospike-backup-service/README.md#upgrading-from-chart-210).
  - `args` is now applied; earlier charts ignored it.
  - The container and probe ports follow `backupServiceConfig.service.http.port`, the HTTPS port is added when
    HTTPS is enabled, and `service.port` is now only the Service port.
  - Probes follow the configured context path.
  - One pod per release: `replicaCount` above `1` and `autoscaling.enabled: true` fail the install, and the chart
    no longer creates a HorizontalPodAutoscaler.
  - The Deployment uses the `Recreate` strategy, so an upgrade stops the old pod before starting the new one.
- The Docker image is based on Alpine 3.24 (latest 3.24.x patch release) instead of `alpine:latest`,
  and no longer installs the unused `shadow` package. It now creates `/var/log/aerospike-backup-service`
  owned by the service user, so the default `file-writer` path works without mounting a volume.
- A configuration source that cannot be written (a configuration served over HTTP(S), or a read-only file such as
  a ConfigMap mount) is reported as `405` instead of `503`; `503` remains for write failures a retry may fix.
- Configuration write failures are no longer reported as `400`: a rejected change is `400`, a configuration that
  could not be persisted is `503`, and a scheduler that could not be reloaded is `500`.

### Fixed

- A configuration change is persisted before it is applied in memory, so a failed write no longer leaves the running
  configuration out of sync with the file.
- A cron expression that never fires again (for example, pinned to a past year) is rejected with `400` instead of
  being saved and silently stopping the routine's backups. Applying a validated configuration can no longer fail.
- The `"[secret]"` placeholder is rejected where there is no stored value behind it (a configuration file or URL,
  `/v1/config/apply`, restore requests) instead of being used as the credential.
- An encryption `key-secret` read from a Secret Agent requires `secret-agent` on the routine that runs the policy,
  not on the policy; policies can again be defined before the routines that use them.
- Removed a duplicate `enum` key from the generated OpenAPI spec and configuration schema.

### Known limitations

- Restore namespace remapping (`policy.namespace`) supports a single namespace only: the restore must
  contain exactly one namespace, equal to `policy.namespace.source`. Otherwise the restore is rejected
  upfront with `namespace remap from "<source>" requires the restore to be scoped to exactly that namespace`.
  - Restore by path (`/v1/restore/full`, `/v1/restore/incremental`): point `backup-data-path` at a single
    namespace's backup (the `key` returned by `GET /v1/backups/full`) and run one restore per namespace.
  - Restore by timestamp (`/v1/restore/timestamp`): remapping works only for routines that back up a
    single namespace.
  - To restore several namespaces without remapping, omit `policy.namespace`; the destination cluster
    must have namespaces with the same names.

## [3.7.0] - 2026-09-29

### Added

- HTTPS listener (`service.https`) with optional mTLS, CRL-based client certificate revocation, TLS
  material reload without restart, and PKCS#8 encrypted keys.
- Cumulative incremental backups: `incr-mode` on backup policy (`differential` or `cumulative`).
- `schedule-timezone` on `service.backup` and on backup routines: cron schedules can run in UTC
  (default), the host timezone, or a named IANA zone. Backup paths remain UTC.
- `filter-exp` on backup routines for partial backups.
- Set index support.

### Changed

- **Breaking:** secrets are returned as `"[secret]"` by the configuration API and redacted in logs;
  sending `"[secret]"` back on `PUT` keeps the stored value.
- **Breaking:** stricter configuration validation: entity names must be a single path segment,
  paths must be clean, secret references are checked at load, and `compression`/`encryption`
  policies must set `mode`.
- **Breaking:** an empty rate-limiter `white-list` limits every client; use `0.0.0.0/0` to exempt all.
- A failed namespace is retried in its own attempt folder and no longer deletes other namespaces'
  data; permanent failures are not retried, and a namespace that cannot start fails the run.
- Retention deletes only completed incrementals; partial backups left by a crashed run are removed
  at startup.

### Security

- **Breaking:** the `.deb` and `.rpm` packages run the service as the unprivileged
  `aerospike-backup-service` account under a systemd sandbox. The config file is owner-only, backup
  artifacts are no longer world-readable, the unit file moves to `/usr/lib/systemd/system`, and
  logs move to `/var/log/aerospike-backup-service/`. See [docs/migration.md](docs/migration.md).
- Local-storage backups are created owner-only (files `0600`, directories `0700`) in every
  deployment.
- Hardened Helm and Kubernetes deployment defaults.

## [3.6.2] - 2026-08-26

Hotfix release built on [backup-go v0.11.1](https://github.com/aerospike/backup-go/releases/tag/v0.11.1).

### Fixed

- A namespace backup could fail entirely when `sindex-list` returned an index type that ABS did not recognize,
  including set indexes (Aerospike Database 8.1.2 and later). Unrecognized index types are now logged as a
  warning and skipped instead of failing the backup; set indexes themselves remain unsupported for backup.

## [3.6.1] - 2026-07-23

No functional changes; see 3.6.0 below.

## [3.6.0] - 2026-07-23

### Added

- Compact backups: a `compact` flag on backup policy skips base-64 encoding for BLOB types (Bytes, HLL, RawMap,
  RawList), producing smaller backup files.
- Restore-by-timestamp `source`/`source-name` and `destination`/`destination-name` overrides.
- Restore-by-timestamp `unique` option: existing records remain unchanged, only new records are added.
- New metrics: `aerospike_backup_service_backup_in_progress`, `aerospike_backup_service_restore_events_total`.

### Changed

- Restore job `status` values are now lowercase (`running`, `success`, `failure`, `canceled`), previously
  `Running`/`Done`/`Failed`/`Canceled`.
- Default log level changed from `DEBUG` to `INFO`.
- Default cloud storage `min-part-size` increased from ~5 MB to 50 MB (S3, Azure, GCP).
- Backup scan `parallel` is now enforced per routine instead of per namespace.
- `aerospike_backup_service_backup_progress_pct` is now high-precision (float, no rounding).

## [3.5.0] - 2026-03-10

No user-facing changes tracked in this file for this release; see the GitHub release notes.

## [3.4.0] - 2025-11-05

### Added

- Rack-aware backups via a new `rack-list` field on backup routines.
- Human-readable timestamp suffixes in backup paths via `timestamp-format` (ISO/EU/US) on the backup common config.
- Scan policy properties `max-concurrent-nodes` and `use-scan-compression` on backup policy.

### Changed

- **Breaking:** `prefer-racks` moved from the backup routine to the Aerospike cluster configuration.

## [3.3.1] - 2025-09-21

Patch release; see the GitHub release notes.

## [3.3.0] - 2025-08-21

### Added

- Aerospike 8.1 support.
- Independent read/write parallelism tuning via `parallel-write` on backup policy.

### Changed

- **Breaking:** TLS configuration validation is now stricter; previously-accepted incomplete/inconsistent settings
  may now fail validation at startup.
- **Breaking:** storage config removed from `RestoreTimestampRequest`; storage is read from the routine instead.

### Fixed

- Backup reader no longer exceeds the configured number of concurrent scanning threads.
- Backup retention policy application; retention is now paused during restore.
- Handling of missing routines, full backup counters, and config-application race conditions.
- Bandwidth limiter throughput predictability.

### Security

- Dependencies updated to incorporate the latest security fixes.

## [3.2.0] - 2025-07-08

### Added

- Restore Jobs endpoint: `GET /v1/restore/jobs`, with filtering by time range and status.
- `min-part-size` support for Azure and GCP storage (previously S3-only).
- Automatic masking of private keys in logs.
- New metrics: `aerospike_backup_service_backup_events_total`, `aerospike_backup_service_backup_duration_seconds`,
  `aerospike_backup_service_last_successful_backup_timestamp`, `aerospike_backup_service_restore_in_progress`.

### Changed

- **Breaking:** `namespaces` on a backup routine is now mandatory (previously omitting it backed up all namespaces).
- **Breaking:** `bandwidth` on restore policy is now specified in MiB/s instead of bytes per second (minimum 8 MiB/s).

### Removed

- Root permissions requirement to run the service.
- `aerospike_backup_service_restore_progress_pct` metric (caused high-cardinality time series); use the restore
  status endpoint instead.

## [3.1.0] - 2025-05-15

### Added

- Strict configuration validation at startup.
- Partition-list filtering for backups (`partition-list` on backup routine).
- Object storage class support for S3, Azure Blob Storage, and Google Cloud Storage.
- `concurrent-incremental` flag on backup policy, to allow incremental backups to run alongside full backups.
- `with-cluster-configuration` flag on backup policy, to skip cluster config backup.

## [3.0.0] - 2025-01-14

### Added

- Separate storage schemas per provider type (`local-storage`, `s3-storage`, `azure-storage`, `gcp-storage`),
  replacing the unified v2 `Storage` schema.
- Configurable `RetentionPolicy` (`full`/`incremental` counts) for backup policies, replacing `KeepAll`/`RemoveAll`/
  `RemoveIncremental`.
- `node-list` property on backup routines to back up specific cluster nodes only.
- `extra-ttl` restore policy field.
- Optional `secret-agent` property on credentials, for storing passwords and TLS certificates externally.

### Changed

- **Breaking:** configuration API changes now apply immediately; the separate "apply" step from v2 was removed
  (an `apply` endpoint remains, for reloading a config file modified externally).
- **Breaking:** the `secret-agent` configuration field (singular) was renamed to `secret-agents` (plural).
- **Breaking:** restore requests now require a `backup-data-path` field; the `Storage.path` field is the storage
  root only and can no longer be reused as the backup data location.

[3.8.1]: https://github.com/aerospike/aerospike-backup-service/compare/v3.8.0...HEAD
[3.8.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.7.1...v3.8.0
[3.7.1]: https://github.com/aerospike/aerospike-backup-service/compare/v3.7.0...v3.7.1
[3.7.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.6.2...v3.7.0
[3.6.2]: https://github.com/aerospike/aerospike-backup-service/compare/v3.6.1...v3.6.2
[3.6.1]: https://github.com/aerospike/aerospike-backup-service/compare/v3.6.0...v3.6.1
[3.6.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.5.0...v3.6.0
[3.5.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.4.0...v3.5.0
[3.4.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.3.1...v3.4.0
[3.3.1]: https://github.com/aerospike/aerospike-backup-service/compare/v3.3.0...v3.3.1
[3.3.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.2.0...v3.3.0
[3.2.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.1.0...v3.2.0
[3.1.0]: https://github.com/aerospike/aerospike-backup-service/compare/v3.0.1...v3.1.0
[3.0.0]: https://github.com/aerospike/aerospike-backup-service/compare/v2.0.1...v3.0.0
