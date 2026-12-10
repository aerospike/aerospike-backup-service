# ABS integration test requirements

## 1. Scope

- **In scope:** the tests in `test/integration`. They cover scan mode and server mode, with ABS
  running in-process against real Aerospike nodes, Secret Agent and storage emulators. They test
  **ABS code**; overlap with other tests follows D6.
- **Out of scope:** load, stress, long-duration and performance tests; restarting ABS mid-job;
  recovery after an outage; multi-node clusters; XDR; real cloud accounts; large data; C-to-Go
  compatibility. Anything a library or the server itself does also stays out (see §6).

## 2. Time budget

- **A1.** The whole run must finish in ≤10 min wall time at 8 shards on the standard 4-CPU runner.
  On 2026-12-08 the integration step took 4m19s–4m37s in CI.
- **A2.** No test has its own time cap. Slow tests are spread out by listing them in `slowTests`.
- **A3.** A test uses a real strict server backup (about 45 s) only when strict behaviour is what it
  tests. When only the backup's metadata matters, it seeds fixture backups in storage.
- **A4.** `INTEGRATION_TIMEOUT` is set to 10m so CI enforces A1.

## 3. Where a check belongs

- **C1.** If a check can pass without a container, it is a unit test. That covers validation and
  400s, DTO-to-library mapping, chain building, retention selection, retry classification, rate
  limiting and listing filters.
- **C2.** What an option does once ABS has passed it on belongs to backup-go or the server. ABS
  proves that it passes the option, with a unit test (for example `TestMakeBackupConfig*`).
- **C3.** An integration test is justified only when ABS code crosses a real boundary: the cluster,
  storage, Secret Agent, the HTTP listener, the scheduler running real jobs, or the server's job
  API.

## 4. No duplicates

- **D1.** Two tests duplicate each other when they run the same ABS code path against the same
  external contract. Scan and server tests of the same feature are not duplicates.
- **D2.** Each axis has one owner:
  - transport and auth → `AuthSuite`
  - storage provider and credentials → `StorageSuite`
  - scan-mode orchestration → `BackupSuite`
  - server-mode differences → `ServerBackupSuite`

  Every other test uses the defaults for the axes it doesn't own.
- **D3.** Code shared by both modes is tested once, in scan mode. That means the scheduler, the
  config API, the HTTP listener and secret resolution.
- **D4.** A test checks that a limit reached the job, for example in the server job's fields. It
  never measures throughput.
- **D5.** Each requirement has exactly one test, and that test's doc comment names the requirement
  ID.
- **D6.** An integration test may overlap a unit test when it runs on a container that is already
  up and covers a base user flow end to end. It goes when it covers only library or server
  behaviour, or only validation or config loading (C1). An overlap that needs an extra container
  start or a real strict server backup must earn that cost.

## 5. Test quality

- **Q-a.** Tests don't depend on order and are safe to shard. They share only the suite's
  containers, and `SetupTest` resets state.
- **Q-b.** Tests poll with `eventually` and never sleep to synchronise. The one exception is the
  whole-second boundary sleep that server incrementals need.
- **Q-c.** Round trips use random data, so no backup left over from another test can satisfy them.
- **Q-d.** A known defect is skipped with `t.Skip("BKRS-nnn: …")`, and the test still asserts the
  correct behaviour.
- **Q-e.** A test that flakes is skipped with a ticket the same day. Retrying in CI is not the fix.

## 6. Owned by backup-go

These are library behaviour (C2), so they don't belong in ABS tests:

- data-type fidelity, big and deeply nested records
- what compact, file-limit, bandwidth, records-per-second, socket and total timeouts, node-list,
  partition-list and sealed actually do
- restore policies: unique, replace, no-generation, extra-ttl, set and bin filtering at restore,
  namespace mapping, batch writes, tps
- encryption and compression algorithms, including failing on a wrong or missing key
- set-list, bin-list and UDF handling during a scan backup

## 7. Base functionality

✅ covered · ⏸ skipped for a known defect · — not applicable

| ID  | Capability | Scan | Server |
|-----|------------|------|--------|
| B1  | Full backup is listed with correct metadata. Restore by path brings the data back and updates the metrics | ✅ | ✅ |
| B2  | Incremental chain, including an empty incremental. Restore by timestamp. Restoring to a time before any backup fails cleanly | ✅ | ✅ |
| B3  | Cumulative incremental mode | ✅ | ✅ |
| B4  | Indexes round-trip, and their counts are reported | ✅ | ✅ |
| B5  | UDFs round-trip | — (§6) | ✅ |
| B6  | Routine scope (set-list, bin-list, filter-exp) is applied by the server job | — (C2) | ✅ |
| B7  | A routine with several namespaces, or with an empty namespace list (meaning all of them): each namespace is listed, restoring all of them by timestamp works, and one namespace restores on its own by path | ✅ | ✅ |
| B8  | Encryption key taken from Secret Agent | ✅ | — (not supported) |
| B9  | Retention removes expired backups from storage and from the listing | ✅ | ✅ |
| B10 | The scheduler fires on its own: a cron backup runs, disable stops it, enable resumes it, and a scheduled delay runs once | ✅ | — (D3) |
| B11 | A running backup reports progress. Cancelling it records the cancel, lists nothing and leaves nothing running. One test covers both | ✅ | ✅ |
| B12 | A backup against a missing dependency (a namespace the cluster lacks, or an unreachable endpoint) counts a failure and sets no last-backup time. In scan mode it also uses up its retries and lists nothing; server mode has no ABS retries (`retry-policy` is scan-only) | ✅ | ✅ |
| B13 | A restore failure (bad path, or a destination that can't be reached) is reported in the job status | ✅ | ✅ |
| B14 | A restore job can be cancelled, and its status read | ✅ | ✅ |
| B15 | Cluster configuration can be retrieved from a backup | ⏸ | ✅ |
| B16 | Config changed through the REST API takes effect after apply. Adding storage, a policy and a routine lets a backup run on the new routine; deleting a routine stops its scheduling | ✅ | — (D3) |
| B17 | Cluster transport and auth matrix | ✅ | — (D2) |
| B18 | Storage provider × credential source | ✅ | S3 ✅ |
| B19 | HTTPS listener | ✅ | — |
| B20 | Server-mode specifics: consistency, how a chain splits into jobs, request refusals, options landing in the job's fields | — | ✅ |
| B21 | Backup and restore on a secured cluster, with ABS logged in as a user holding only `backup-admin`, `restore-admin` and `truncate` | — | ✅ |

B21: security is on for the whole `ServerBuildSuite` (an empty `security {}` stanza in
`serverConf`, the user created at suite setup), so every server test proves the minimal
roles without an extra node.

## 8. Changes to the existing suite

A removed check is covered by a unit test before the integration test goes.

| Suite | Keep | Change |
|-------|------|--------|
| `BackupSuite` | `TestRestoreByPath`, `TestRestoreByTimestampWorkflow`, `TestRestoreByTimestampCumulativeWorkflow`, `TestBackupRestoreWithIndexes`, `TestBackupRestoreWithSecretAgentEncryption`, `TestHTTPSListenerWithSecretAgentKeyPassword` | Replace `TestBackupWithFilterExpression` with a unit test of the filter-exp mapping. Drop `TestClusterRejectsUnparsableFilterAsParameterError`: no ABS code runs |
| `StorageSuite` | S3: static credentials, Secret Agent, default chain, named profile. GCP: key JSON. Azure: shared key, SAS token | Drop the GCP and Azure Secret Agent variants (same resolver as S3). Replace the GCP key-file and no-auth subtests with unit tests |
| `AuthSuite` | Plain: literal password, Secret Agent. Server TLS. Mutual TLS: INTERNAL, PKI | Replace the password-path and the Secret Agent key-file-password subtests with unit tests |
| `ServerBackupSuite` | Everything not listed here, including `TestServerBackupRestoreWithIndexes` | Merge `TestServerSetList`, `TestServerBinList`, `TestServerFilterExpression`, `TestServerNoIndexes` and `TestServerBackupLimits` into one test that checks the server job's fields after one backup. Replace `TestServerRestoreRequestRejected` and `TestServerNonS3Storage` with unit tests. Drop `TestServerFuzzyBackup/strict_by_path` (same check as `TestServerStrictRestoreOfFuzzyBackupRejected/by_path`) and `TestServerRestoreByTimestampIntoEmptyNamespace/fuzzy_into_live` (server generation rule) |
