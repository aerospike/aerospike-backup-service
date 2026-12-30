# Migration Guide

Upgrade notes and breaking changes between releases. For a terser, dated list of what shipped in each release, see
[CHANGELOG.md](../CHANGELOG.md).

## v3.7 -> v3.8

#### Breaking changes

- **`use-services-alternate` requires an alternate address on every node** — the service now uses aerospike-client-go
  v8.11.0, which refuses to connect to a node that has no alternate address when a cluster sets
  `use-services-alternate: true`. Earlier versions could still connect in some cases, for example to a single-node
  cluster, or when every node was listed in `seed-nodes`. The option is `false` by default; clusters that do not set it
  are not affected.

  Backups and restores of an affected cluster fail, and the service log shows `ALTERNATE_ADDRESS_MISSING`, or
  `Node not found for partition` when only some of the nodes have no alternate address. A restore that fails this way
  may already have written some records.

  **Before** upgrading, check each node. An empty result means that it has no alternate address:

  ```shell
  asinfo -v service-clear-alt   # service-tls-alt when the service connects over TLS
  ```

  If any node has none, do one of the following:
    - Set `alternate-access-address` on every node (`tls-alternate-access-address` for TLS).
    - Remove `use-services-alternate` from the cluster, if the service can reach the regular addresses of the nodes.

- **A delta CRL in `crl-file` is refused** — the service does not start when the `crl-file` of `service.https` contains a
  delta CRL, and reports `contains a delta CRL; only full CRLs are supported`. If a delta CRL is written to the file
  while the service runs, the last valid CRL stays in use. Earlier versions could use the delta instead of its base CRL,
  and then accepted certificates that were revoked in the base.

  **Before** upgrading, check each CRL in the file. A delta CRL has a `Delta CRL Indicator` extension. `openssl crl`
  reads only the first CRL of a file, so split a bundle first:

  ```shell
  openssl crl -in crl.pem -noout -text | grep "Delta CRL Indicator"   # add -inform DER for a DER file
  ```

  Replace a delta CRL with the full CRL of the same issuer.

- **Stricter configuration validation** — the service does not start with a configuration file that contains one of the
  values below, and the REST API rejects them with `400`. The set, bin and S3 rules also apply to restore requests. The
  rules are the same in both backup modes.

  | Setting | Rejected | What to do |
  |---------|----------|------------|
  | `conn-timeout` of a cluster | `0` or less | Remove it to use the default, or set a positive value. |
  | `timeout` of a secret agent | `0` | Remove it to use the default, or set a positive value. |
  | `partition-list` | Spaces, signs, or leading zeros in a range, such as `0, 100`, `+5`, `05-10` or `5-010` | Write `0,100`, `5` or `5-10`. Backups with such a list already failed. |
  | `set-list` | Names over 63 bytes, invalid UTF-8, `,`, `;`, <code>&#124;</code> or a control character | Remove the name. To back up a set whose name has one of these characters, leave out `set-list`. |
  | `bin-list` | Names over 15 bytes, invalid UTF-8, `,`, `;`, <code>&#124;</code> or a control character | Remove the name. To back up a bin whose name has one of these characters, leave out `bin-list`. |
  | Routine name | `;`, <code>&#124;</code> or a line break | Rename the routine. Its existing backups stay in the folder of the old name. |
  | `path`, `bucket`, `s3-region`, `s3-profile` and `s3-endpoint-override` of S3 storage | `;`, <code>&#124;</code>, a line break or a NUL byte | Use a value without these characters. |

  Earlier versions used the default in place of `conn-timeout: 0` for scheduled and on-demand backups. Those backups now
  also apply other settings that are explicitly `0` or `false`, so check that such values are intended.

- **IPv6 listener addresses are given without brackets** — the service does not start when the `address` of
  `service.http` or `service.https` has brackets. Earlier versions accepted only the bracketed form.

  When you upgrade, remove the brackets: `[::]` becomes `::`, and `[::1]` becomes `::1`. IPv4 addresses and the
  default are not affected.

- **Backups of Aerospike 8.2.1 or later cannot be restored by earlier versions** — this applies to every backup that
  v3.8 takes from such a cluster, even if it stores no vectors. If you roll back to v3.7, keep a v3.8 instance to
  restore those backups.

## v3.6 -> v3.7

This release redacts secret fields in configuration API responses, changes how secrets are updated via the REST API,
and runs the `.deb`/`.rpm` installation as an unprivileged service account under a systemd sandbox.

#### Breaking changes

- **Configuration API secret redaction** — GET endpoints (`/v1/config`, `/v1/config/clusters`, `/v1/config/storage`,
  and related read paths) no longer return literal secret values. Literal passwords, keys, and similar fields are
  replaced with the fixed sentinel `"[secret]"`. Secret Agent references (`secrets:...`) are still returned as-is.
- **PUT requests must preserve the sentinel** — If you use a GET → edit other fields → PUT workflow, leave every
  unchanged secret field as `"[secret]"`. The service treats that sentinel as “keep the stored value” and will not
  overwrite the real secret. To change a secret, send the new literal value or a new Secret Agent reference explicitly.
  Sending `"[secret]"` for a newly added entity (with no stored secret yet) is invalid.

- **The packaged service no longer runs as root** — the `.deb` and `.rpm` packages create the system account
  `aerospike-backup-service` and the unit runs as it, under a systemd sandbox (`ProtectSystem=strict`,
  `ProtectHome=true`, no capabilities, `UMask=0027`). Four things change for an existing installation, and each one
  fails at runtime rather than at startup, so check them **before** upgrading:
    - **Local storage outside the service's own directories stops working.** Only
      `/etc/aerospike-backup-service`, `/var/lib/aerospike-backup-service` and `/var/log/aerospike-backup-service`
      are writable. A routine whose `local-storage` path points anywhere else fails with
      `read-only file system` on its next run. Grant the path and hand it to the account:

      ```shell
      sudo systemctl edit aerospike-backup-service     # [Service] / ReadWritePaths=/srv/backups
      sudo chown -R aerospike-backup-service:aerospike-backup-service /srv/backups
      sudo systemctl daemon-reload && sudo systemctl restart aerospike-backup-service
      ```

      A worked example ships at `/usr/share/doc/aerospike-backup-service/local-storage-path.conf.example`.
    - **Cloud credentials under `/root` or `/home` become unreachable.** `ProtectHome=true` hides both, and the
      account's home is `/var/lib/aerospike-backup-service`. Move `~/.aws/credentials` (or the GCP/Azure equivalent)
      under that home, or supply credentials through `/etc/default/aerospike-backup-service` (deb) or
      `/etc/sysconfig/aerospike-backup-service` (rpm), which the unit reads if present.
    - **Operator-supplied TLS material must be readable by the account.** Cluster and HTTPS `cert-file`, `key-file`,
      `cafile` and `password-path` files that are `0600 root:root` can no longer be read. Make them `0600` and
      owned by `aerospike-backup-service`. These files are re-read on every handshake, so the failure appears at connection time, not at startup.
    - **A listener below port 1024 no longer binds.** The unit drops every capability. Grant just the one back with a
      drop-in: `AmbientCapabilities=CAP_NET_BIND_SERVICE` and `CapabilityBoundingSet=CAP_NET_BIND_SERVICE`.
- **Local backup files are owner-only** — in every deployment, not only the packages, `local-storage` backups are
  created with files `0600` and directories `0700`, owned by the account the service runs as. The modes are fixed and
  do not follow the umask, so adding another account to the service's group does not give it access. Anything that
  read backups as another user, such as a separate `asrestore` account, a log shipper, rsync or an NFS consumer, must
  now run as the service account, for example `sudo -u aerospike-backup-service asrestore ...`, or restore through
  the service's REST API. Cloud storage is not affected.
- **The configuration file is owner-only** — every install and upgrade sets it to `0600`, owned by
  `aerospike-backup-service`, because it holds cluster passwords and cloud keys.
- **The log file directory moves** — from `/var/log/` to
  `/var/log/aerospike-backup-service/`, a directory systemd creates and owns. The
  postinstall script moves an existing log and its rotated siblings into it. If you kept a customised configuration
  file, update `service.logger.file-writer.filename` to match: the old path is no longer writable, and the service
  refuses to start when its log file is not writable, so systemd restarts it in a loop. The journal shows
  `log file "/var/log/aerospike-backup-service.log" is not writable`.
- **The unit file moves to `/usr/lib/systemd/system`** — it is vendor-owned there and is replaced on every upgrade.
  Local changes belong in a drop-in (`systemctl edit aerospike-backup-service`). A pre-hardening copy left in
  `/etc/systemd/system` would silently override the new unit and keep the service running as root, so postinstall
  moves it to `aerospike-backup-service.service.pre-hardening.bak` and says so; re-apply those changes as a drop-in.
  Because of this, **downgrading** to a pre-hardening package needs a purge first — `dpkg` does not restore a
  conffile that is no longer present, so the old package's `postinst` fails on `systemctl enable`:

  ```shell
  sudo apt-get purge -y aerospike-backup-service
  sudo apt-get install -y ./aerospike-backup-service_<old-version>_amd64.deb
  ```
- **RPM only: re-enable the service after this one upgrade** — the guard that stops an upgrade from disabling the
  service ships *in* this release, so it cannot protect the upgrade that installs it. The previous package's
  `%preun` still runs and leaves the service stopped and disabled:

  ```shell
  sudo systemctl enable --now aerospike-backup-service
  ```

  Upgrades from this release onward are unaffected. The `.deb` path does not have this problem.

- **Configuration API error status codes** — the endpoints that change configuration
  (`POST`/`PUT`/`DELETE` under `/v1/config/routines`, `/v1/config/storage`, `/v1/config/clusters` and
  `/v1/config/policies`, plus the routine `enable`/`disable` toggles) now answer with the status that describes
  the outcome, instead of collapsing everything onto `400 Bad Request`:

  | Condition | Before | Now |
  | --- | --- | --- |
  | The named routine, storage, cluster or policy does not exist | `400` | `404 Not Found` |
  | The name is already taken (`POST`) | `400` | `409 Conflict` |
  | A backup routine still references the entity being deleted | `400` | `409 Conflict` |
  | Malformed body, failed validation, unreachable TLS endpoint | `400` | `400` (unchanged) |

  `GET` already answered `404` for a name it could not resolve; the mutating verbs now match it, and a `404` body
  reads the same as the `GET` one (`routine "daily" not found`) rather than the nested
  `invalid request: failed to update configuration: ...` string.

  A client that treats any non-2xx as a failure needs no change. A client that branches on `400`, or that
  string-matches the response body to tell "does not exist" from "bad payload", must branch on the status code
  instead — a delete-if-present flow, for example, becomes "treat `404` as already deleted".
- **Config element names** — Routine, policy, storage, secret agent have stricter validation: they cannot start or end with whitespace or contain path traversal sequences.

- **Compression and encryption policies must state their mode** — a `compression` or `encryption` block that is
  present must set `mode` explicitly; A `compression` block without `mode` is now rejected at startup.
  For compression, `ZSTD` requires `level` (-1 to 22) and `NONE` must not set it. To disable compression or
  encryption, either set `mode: NONE` or omit the block.

#### Improvements

- **HTTPS listener configuration** — Optional [`service.https`](readme/dto/dto.serverconfighttps.md) defines a sibling
  HTTPS listener (default port 8443) with TLS fields (`cert-file`, `key-file`, `min-version`, `cipher-suites`,
  `client-ca-file`, `client-auth`). Omitting `https` keeps today's plaintext HTTP-only behavior. Both
  [`service.http`](readme/dto/dto.serverconfighttp.md) and `service.https` use `disabled` (default `false`). At least
  one listener must remain enabled; if both are enabled, their ports must differ. Rewriting `cert-file`,
  `key-file`, `client-ca-file`, and `crl-file` at the same paths reloads HTTPS TLS material without a restart; see
  [Credential Rotation](security.md#credential-rotation). `crl-file` requires `client-ca-file` and
  `client-auth: require-and-verify`. A missing matching CRL, or an expired or future-dated CRL, rejects
  the client handshake. OCSP is not supported.
- **HTTP server timeouts** — The HTTP server now bounds `ReadTimeout`, `WriteTimeout`, and `IdleTimeout` in addition
  to the existing `timeout` (`ReadHeaderTimeout`). Defaults are 30s / 60s / 120s respectively. Configure them under
  [`service.http`](readme/dto/dto.serverconfighttp.md) as `read-timeout`, `write-timeout`, and `idle-timeout`
  (milliseconds). Existing configs that omit these fields pick up the new defaults automatically.
- **Backup schedule timezone** — Optional `schedule-timezone` on [`service.backup`](readme/dto/dto.backupcommonconfig.md)
  (restart required) and on each [backup routine](readme/dto/dto.backuproutine.md). Cron expressions default to UTC.
  Backup folder names and `timestamp-format` suffixes are always UTC, including on hosts that are not UTC.

## v3.5 -> v3.6

This release adds compact backups, more flexible restore-by-timestamp, performance optimizations in the record
reader/writer, and improved observability.

#### Breaking changes

- Restore job `status` values are now lowercase: `running`, `success`, `failure`, `canceled` (previously `Running`,
  `Done`, `Failed`, `Canceled`).
- Default log level changed from `DEBUG` to `INFO`. Set `logger.level: DEBUG` explicitly if you rely on verbose logging.
- Default cloud storage `min-part-size` increased from ~5 MB to 50 MB (S3, Azure, GCP).
- Backup scan `parallel` is now enforced per routine instead of per namespace. In routines with multiple namespaces,
  total concurrent scans across all namespaces are capped at `parallel` (previously each namespace could run up to
  `parallel` scans independently).

#### New features

- **Compact backups** — A `compact` flag in [backup policy](readme/dto/dto.backuppolicy.md) skips base-64 encoding
  for BLOB types (Bytes, HLL, RawMap, RawList), producing smaller backup files.
- **Restore-by-timestamp overrides** — Optional `source` / `source-name` and `destination` / `destination-name` fields
  in [restore-by-timestamp requests](readme/dto/dto.restoretimestamprequest.md). When both storage and destination
  are overridden, a routine does not need to be configured.
- **Restore-by-timestamp with `unique`** — Existing records remain unchanged; only new records are added from the backup.

#### Improvements

- Performance improvements in the record reader/writer.
- High-precision `aerospike_backup_service_backup_progress_pct` metric (float, no rounding); record-count estimate
  recalculates every 10 minutes during backup.
- New metrics: `aerospike_backup_service_backup_in_progress`, `aerospike_backup_service_restore_events_total`.


## v3.3 -> v3.4

This release delivers bug fixes and incremental improvements based on customer feedback. The primary addition is
rack‑aware backups.

#### Breaking changes

- The `prefer-racks` configuration field has moved from the [Backup routine](readme/dto/dto.backuproutine.md) to
  the [Aerospike Cluster](readme/dto/dto.aerospikecluster.md) configuration. Update your configuration accordingly.

#### New features

- Rack‑aware backup
    - A new `rack-list` field has been added to the [Backup routine](readme/dto/dto.backuproutine.md).
    - It allows you to specify a list of racks to back up. Only nodes belonging to the specified racks will be scanned.
    - This field is mutually exclusive with `prefer-racks`, `node-list`, and `partition-list`.

- Human‑readable timestamps in backup paths
    - A new `timestamp-format` field is available in
      the [Backup common config](readme/dto/dto.backupcommonconfig.md).
    - Allowed values:
        - ISO (e.g., `2006-01-02T15-04-05`)
        - EU (e.g., `02-Jan-2006-15-04-05`)
        - US (e.g., `Jan-02-2006-15-04-05`)
    - This field is optional. By default, ABS uses the Unix epoch timestamp to differentiate backups. When
      `timestamp-format` is set, a human‑readable timestamp is appended as a suffix to the epoch value. Functionality is
      unaffected.

- Scan policy configuration properties
    - The [Backup policy](readme/dto/dto.backuppolicy.md) adds two optional fields:
        - `max-concurrent-nodes` — Maximum number of concurrent requests to server nodes. Default: issue requests to all
          nodes in parallel.
        - `use-scan-compression` — Enables built‑in compression during scan operations (Aerospike Server Enterprise
          Edition only).
    - Both fields are optional; they do not change functionality but may affect performance.

## v3.2 -> v3.3

This release includes minor breaking changes and numerous fixes to improve the
reliability of backup and restore routines. Notable fixes address:

* Backup reader now ensures that no more than the specified number of concurrent threads are scanning simultaneously.
* Backup retention policy application; Retention is on pause during restore.
* Handling of missing routines, full backup counters, and race conditions in config application.
* Improved error handling and logging.
* Bandwidth limiter update for more predictable throughput.
* Dependencies updated to incorporate the latest security fixes.

#### Breaking Changes

- TLS configuration validation is now stricter. The service will reject incomplete or inconsistent TLS settings at
  startup. Some configurations that were previously accepted (but not fully valid) may now fail validation. Please
  review your TLS settings to ensure that all required certificate, key, and CA parameters are provided correctly.

- Storage config removed from `RestoreTimestampRequest`.
  Storage details are read from the routine. Because of strict validation, clients must not include storage
  configuration in restore requests anymore.

#### New Features

- Support Aerospike 8.1

- Independent tuning of read and write parallelism.
  New field `parallel-write` can now be configured separately in [backup policy](readme/dto/dto.backuppolicy.md)
  giving operators finer control over performance. By default it is equal to `parallel`.

## v3.1 -> v3.2

This release introduces minor breaking changes and new features.
It is focused on stability and bug fixes, and includes an updated, faster version of the underlying backup library.

#### Breaking Changes

- The `namespaces` field in a [backup routine](readme/dto/dto.backuproutine.md) entry is now mandatory.
  Previously, omitting this field would default to backing up all namespaces.
  To achieve the same behavior now, you must explicitly provide an empty list (`namespaces: []`).
  This change prevents accidental backups of all namespaces if the field is forgotten.

- The `bandwidth` field in the [restore policy](readme/dto/dto.restorepolicy.md) is now specified in MiB/s instead
  of bytes per second. The minimum value for this property is 8 MiB/s.
  This aligns its unit with the equivalent property in the [backup policy](readme/dto/dto.backuppolicy.md) and
  other Aerospike tools.

#### New Features

- **Restore Jobs Endpoint**: A new endpoint [<!-- tag retrieveRestoreJobs -->`GET /v1/restore/jobs`<!-- /tag -->](api-examples.md#retrieve-restore-jobs)
  has been added to retrieve a list of all restore jobs, with options to filter by time range and status.
- **Add min-part-size to Azure and GCP**:
  The `min-part-size` property, previously available only for S3 storage,
  is now supported for both [Azure](readme/dto/dto.azurestorage.md) and [GCP](readme/dto/dto.gcpstorage.md)
  storage. This property allows you to configure the minimum size of individual upload chunks, which can help optimize
  performance for large backups.
- **Removed Root Permissions Requirement**: The backup service no longer requires root permissions to run.
- **Mask Sensitive Data**: The service now automatically masks private keys in the logs, to prevent accidental exposure.

#### Prometheus Metrics Update

New metrics have been added to provide more detailed monitoring of backup and restore operations:

- `aerospike_backup_service_backup_events_total`: A counter for backup events, labeled by routine, type, and outcome.
- `aerospike_backup_service_backup_duration_seconds`: A histogram of backup durations.
- `aerospike_backup_service_last_successful_backup_timestamp`: A gauge for the timestamp of the last successful backup.
- `aerospike_backup_service_restore_in_progress`: A gauge for the number of restore processes currently running.

The `aerospike_backup_service_restore_progress_pct` metric has been removed as it created a new time series for each
restore job, leading to high cardinality issues in Prometheus. Restore progress can now be monitored via the
[`/v1/restore/status/{jobId}`](api-examples.md#restore-job-status) endpoint.

See the [monitoring guide](monitoring.md#monitoring) for details.

## v3 -> v3.1

There is no breaking change in this release, but several new features have been introduced.

#### Strict validation

The backup service performs strict validation of the configuration file during startup.
Invalid configurations will result in errors preventing the service from starting. This will help prevent unexpected
behavior caused by invalid configurations.

#### Filter by partition

Backup routine has new field [`partition-list`](readme/dto/dto.backuproutine.md). When set, the backup service backs up
only the listed partitions of the cluster.
The format supports individual partitions or ranges.

- A range is specified as "<start>-<count>" (e.g., "100-50" backs up 50 partitions starting from 100).
- A single partition is specified as a number (e.g., "0").
- Multiple entries can be comma-separated: e.g., "0,100,200,300,400,500".

By default, all partitions (0 to 4095) are backed up.
This field is mutually exclusive with node-list.

This feature can be used to parallelize backups across multiple instances. Each instance can be assigned a subset of
partitions to back up, ensuring efficient distribution of workload.

#### Support for specifying object storage classes

Every storage provider now supports specifying an object storage class

* `STANDARD`, `GLACIER`, `DEEP_ARCHIVE`etc for S3
* `Hot`, `Cool`, `Cold`, `Archive` for Azure Blob Storage
* `Standard`, `Nearline`, `Coldline`, `Archive` for Google Cloud Storage

Object storage classes define the durability and availability levels for objects within a bucket.
Supported values depend on the chosen storage provider.

#### Concurrent incremental backups

Backup policy has new flag `concurrent-incremental`.

* When false (default), incremental backups are skipped if another backup for same routine is in progress.

* When true, incremental backups can run concurrently with full backups for the same routine.

#### Skip cluster config backup

Backup policy has new field `with-cluster-configuration`.
When false (default), the backup service will exclude cluster configuration from the backup.

## v2 -> v3

#### Storage Object

The `Storage` object schema has been updated in **v3** to improve clarity, modularity, and support for additional
storage types.

- **v2:** Unified schema with a `type` field to differentiate storage types.
- **v3:** Separate schemas for each storage type:
    - `local-storage`
    - `s3-storage`
    - `azure-storage`
    - `gcp-storage`
- Validation ensures **only one storage type** is configured per `dto.Storage`.

**S3 Path Construction**:

- **v2**: S3 paths were constructed as `s3://<bucket>/<path>`.
- **v3**: `bucket` and `path` are now separate fields in `dto.S3Storage`.

Example:

<!-- tag Storage -->

```yaml
aws-s3:
  s3-storage:
    bucket: as-backup-bucket
    path: backups
    s3-region: eu-central-1
azure-blob-storage:
  azure-storage:
    endpoint: http://127.0.0.1:6000/devstoreaccount1
    container-name: testcontainer
    path: backups
    account-name: devstoreaccount1
    account-key: Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==
gcp-gcs:
  gcp-storage:
    key-file-path: key-file.json
    bucket-name: gcp-backup-bucket
    path: backups
    endpoint: http://127.0.0.1:9020
local:
  local-storage:
    path: backups
```
<!-- /tag -->

#### Configuration Management Update

Changes to the configuration API take effect immediately in version 3.0.

Configuration changes in versions prior to 3.0 required an explicit "apply" step after CRUD operations to update the
runtime configuration.

**Key Changes**

- **Config Updates:** Each CRUD update now automatically saves the configuration to the file and applies it to the
  runtime system. No need for a separate "apply" operation.
  The memory config is always in sync with the runtime.
- **Validation:** Invalid configurations will be rejected immediately, not applied and not saved.
- **The running backup processes:** will finish as they are, but:
    - If a routine entry is absent in the updated configuration file, it will not be rescheduled.
    - If the routine entry is updated, it will be rescheduled with the new parameters.

#### Apply Endpoint

The `apply` endpoint reads and applies the configuration from the file (after it was modified externally).

#### Secret Agents

The `secret-agent` configuration field to store the list of secret agents is now named `secret-agents`.

#### Restore Request

In the new version (v3) of the API, the **`restore`** request (`/v1/restore/full` and `/v1/restore/incremental`)
was changed to simplify and streamline the process.

- **v2:** The `Storage` object contained a `path` that was reused as the backup data location.
- **v3:** The `path` in the `Storage` object now only refers to the **root path** of the storage.
  The specific backup data location is now specified using a new required field: **`backup-data-path`**.
  This change allows you to reuse the same storage for different restore requests.

#### Backup Retention Policy

This release introduces a new, configurable **RetentionPolicy** for managing backup storage more effectively.
The feature allows users to specify retention rules for both full and incremental backups, replacing the previous
options `KeepAll`, `RemoveAll`, and `RemoveIncremental`.
Retention policy is an optional part of a backup policy. It consists of two integer fields:

* `full`: The total number of full backups to retain. If not specified, all full backups are kept. The minimum is 1,
  meaning each new full backup deletes the previous one.
* `incremental`: The number of most recent full backups that also retain incremental backups made between them. Cannot
  exceed the value of `full`. If omitted, all incremental backups for existing full backups are kept.
  A value of `0` means that all previous existing incremental backups will be deleted after each full backup is made.

If no retention policy is specified, the system defaults to retaining all full and incremental backups, the same as the
`KeepAll` value in older versions.

After each successfull full backup, all existing backups are scanned to count full and incremental backups.
ABS then removes older full backups and their associated incremental backups as needed to retain only
the last `full` backups and incremental backups for the most recent `incremental` backups.

#### Node list

Backup routine has a new optional `node-list` property.

Node list is a comma-separated list of IP addresses and/or host names followed by port numbers.

```text
<IP addr 1>:<port 1>[,<IP addr 2>:<port 2>[,...]]
<IP addr 1>:<TLS_NAME 1>:<port 1>[,<IP addr 2>:<TLS_NAME 2>:<port 2>[,...]]
```

Back up the given cluster nodes only.
This argument is mutually exclusive to partition-list/after-digest arguments.
Default: back up all nodes in the cluster

##### Extra ttl

A new optional field, `extra-ttl`, has been added to the restore policy configuration.
It specifies the amount of extra time-to-live (TTL) to add to records that have expirable void-times.

#### Secret Agent for cluster

The credential object has a new optional `secret-agent` property that points to a secret agent, one of those listed in
the `secret-agents` configuration parameter.
Secret agent is responsible for storing secrets like passwords and TLS certificates.
`The password` field can contain either the password itself (recommended only for testing), or a path pointing to the
password in the Aerospike Secret Agent (starts with `secrets:`).

The fields `password` and `password-path` are mutually exclusive.

```yaml
dto.Credentials:
  description: Credentials represents authentication details to the Aerospike cluster.
  properties:
    auth-mode:
      description: "The authentication mode string (INTERNAL, EXTERNAL, PKI)."
      enum:
        - INTERNAL
        - EXTERNAL
        - PKI
      type: string
    password:
      description: |-
        The password for the cluster authentication.
        It can be either plain text or path into the secret agent.
      example: testPswd
      type: string
    password-path:
      description: The file path with the password string.
      example: /path/to/pass.txt
      type: string
    secret-agent:
      allOf:
        - $ref: '#/components/schemas/dto.SecretAgent'
      description: |-
        Secret Agent configuration (optional).
        Mutually exclusive with secret-agent-name.
      type: object
    secret-agent-name:
      description: |-
        Secret Agent configuration (optional). Link to one of preconfigured agents.
        Mutually exclusive with secret-agent.
      type: string
    user:
      description: The username for the cluster authentication.
      example: testUser
      type: string
  type: object
```
