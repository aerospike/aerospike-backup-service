# Optional trim: aerospike-client-go and cloud SDKs

Measured on `wasm-validator-spike` against the reactor blob
(`GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -ldflags=-s -w ./spike/validator-wasm`).

Baseline stripped: **21.24 MB raw / 4.86 MB gzip** (22 281 660 / 5 097 692 bytes).

## Cloud SDKs (AWS / Azure / GCP)

**Not in the validator wasm graph as full storage clients.**

`go list -deps ./spike/validator-wasm` (wasip1) does **not** include:

- `cloud.google.com/go/storage`
- `github.com/Azure/azure-sdk-for-go/...`
- `github.com/aws/aws-sdk-go-v2/service/s3`

Those live in [`pkg/service/storage`](../pkg/service/storage) (`s3.go`, `gcp.go`, `azure.go`), which the validator never imports.

A **thin** AWS core (`github.com/aws/aws-sdk-go-v2/aws`) **did** appear, but only because [`pkg/model/secret_agent.go`](../pkg/model/secret_agent.go) imports the **root** `github.com/aerospike/backup-go` for `SecretAgentConfig`. That pulls `backup-go` I/O including `io/storage/local` → `aws/aws`.

Stubbing `ToSecretAgentConfig` (throwaway) **removed AWS from the deps list**. Size change: **~45 KB raw**. Not worth a production split by itself. That import is conversion for backup/restore, not config validation.

## aerospike-client-go

**Is in the validator graph.** Three independent links; **any one keeps the full client in the wasm**:

| Import | Why it exists | On the validator? |
|--------|----------------|-------------------|
| [`pkg/dto/backup_routine.go`](../pkg/dto/backup_routine.go) `as.ExpFromBase64` | parse `filter-exp` | **Yes — the only client-go *validation*** |
| [`pkg/model/auth_mode.go`](../pkg/model/auth_mode.go) `ResolveAuth() as.AuthMode` | map INTERNAL/EXTERNAL/PKI onto a client policy | No. Used when opening a cluster (`pkg/service/aerospike/client_factory.go`) |
| [`backup-go/models`](https://github.com/aerospike/backup-go) `Record` / `Token` / `PartitionFilterSerialized` | same package as `RetryPolicy`, `Metrics`, stats | Yes, via dto/model imports of those thin types |

`backup-go/models` is a single Go package. Importing `models.RetryPolicy` compiles `models.Record`, which imports the **full** client (Lua, bcrypt, TLS, cluster). The linker does not drop it.

Stubbing only `ExpFromBase64` (or only `ResolveAuth`, or only `ToSecretAgentConfig`) therefore **does not shrink the blob**.

## Throwaway: split `backup-go/models`

Local, reverted experiment: moved `Record`, `Token`, `ASBXToken`, `PartitionFilterSerialized` to `github.com/aerospike/backup-go/models/record`. Left retry/metrics/stats/`SIndex`/`UDF` in `models`. Pointed ABS at that tree with `replace`. Did not keep the rest of backup-go compiling in the tree (wasm does not need it if root `backup-go` is not imported).

`go list -deps` on thin `./models`: **no** `aerospike-client-go`.

Stripped wasm:

| Build | client-go in wasm? | Raw | Gzip |
|-------|--------------------|-----|------|
| Baseline (fat `models`) | yes | 21.24 MB | 4.86 MB |
| Split `models` + stub `ToSecretAgentConfig` | **yes** (`ExpFromBase64` + `ResolveAuth`) | 21.21 MB (−37 KB) | 4.85 MB |
| Fat `models` + stub root + stub `ExpFromBase64` + stub `ResolveAuth` | **yes** (via `models.Record`) | 21.21 MB | 4.85 MB |
| Split `models` + stub all three ABS links | **no** | **13.62 MB (−7.6 MB)** | **3.38 MB (−1.5 MB)** |

**Split alone does not move size.** It only enables dropping client-go after ABS also stops importing it from dto/model.

If production still imports root `github.com/aerospike/backup-go` from `ToSecretAgentConfig`, the root package still compiles `Record`/`Token` after a proper backup-go split, and wasm stays ~22 MB.

`absctl` only uses `RetryPolicy`, `BackupStats`, `RestoreStats` — a backup-go version bump after the split, no import rewrite.

## What validation would change

Unchanged: cron, partition list, set/bin uniqueness, selector exclusivity, `filter-exp` + multiple sets, storage, clusters, policies, secret-agent DTO fields, `auth-mode` enum.

The only admission check that uses the client is `ExpFromBase64` in `validateFilterExpression`. Dropping it from the wasm graph means **invalid `filter-exp` payloads pass AKO**; ABS still fails later in [`pkg/service/backupexecutor/scan.go`](../pkg/service/backupexecutor/scan.go) when building `ScanPolicy`.

To keep both a small blob and today’s guarantee: keep real expression parse in native ABS (and/or a package the wasm module does not import).

## What a real trim would require

1. **backup-go:** split `models` vs `models/record` with **no type aliases** in the thin package (aliases still pull the client).
2. **ABS:** dto/model import only thin `models`. Move `ResolveAuth` and `ToSecretAgentConfig` out of the validator package graph (client factory / backup executor can keep them).
3. **`filter-exp`:** either accept weaker wasm checks, or keep `ExpFromBase64` out of the wasm module.

Until (1)+(2), optional trim **does not move gzip off ~5 MB or raw off ~22 MB**. With (1)+(2) and without `ExpFromBase64` in wasm: gzip **3.38 MB** (still GREEN), raw **13.62 MB** (would be GREEN on the 20 MB spike line). CompileModule was **not** re-measured on the 13.62 MB blob; it should drop with code size but the Go runtime remains.

## Recommendation

Do **not** block the wasm plan on this trim. Gzip is already GREEN; raw 20 MB vs 25 MB is an arbitrary spike band, not a kube/wazero cliff. Ship reactor ABI and compile-once (optionally persist wazero `CompilationCache` on disk).

If raw size or cold `CompileModule` (~3.5 s on the 22 MB blob) becomes a problem: do the **backup-go `models` split plus ABS graph isolation**, not an `ExpFromBase64` stub by itself. Decide separately whether wasm must keep expression parsing.
