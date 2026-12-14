# WASM Validator Feasibility Spike — Results

Branch: `wasm-validator-spike` off `dev`  
Date: 2026-09-07  
Harness: `spike/out/spike-host` (wazero v1.9.0, darwin/arm64)  
ABI: **WASI reactor** (`-buildmode=c-shared`, long-lived instance, exported `validate`)

## Thresholds

See [THRESHOLDS.md](THRESHOLDS.md).

## Setup confirmed

- **Reactor wasm build without `git submodule init`:** PASS (`GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared ./spike/validator-wasm/`).
- **Guard tests:** `go test ./spike/ -run Wasip1` should PASS.

## Measurements

| Metric | Command ABI (prior) | Reactor ABI (this run) | Verdict |
|--------|---------------------|------------------------|---------|
| Blob raw | 21.77 MB | 21.79 MB | AMBER (20–50 MB) |
| Blob gzip | 4.97 MB | 4.97 MB | **GREEN** (< 6 MB) |
| CompileModule (once) | ~3.4 s | 3.49 s | AMBER (2–5 s) |
| Native p50 / p95 / p99 | 15.8 / 17.9 / 20.0 ms | 16.5 / 18.4 / 19.5 ms | baseline (process spawn) |
| Wasm p50 / p95 / p99 | **144 / 154 / 174 ms** | **22.2 / 24.2 / 28.2 ms** | **GREEN** (< 100 ms) |
| Wasm / native p99 | ~8.7× | ~1.45× | reactor vs native validate-in-process still includes alloc/copy |
| Parity native vs wasm | 9/9 | 9/9 | **GREEN** |
| Safety: `_start` hang + timeout | PASS | PASS | PASS |
| Safety: mem bomb | PASS | PASS | PASS |
| Safety: exported `hang` + timeout | n/a | PASS (`deadline exceeded`) | PASS |

## Parity details

- **PASS** `config/config.yml`
- **PASS** `config/minio_config.yml` (deprecated `remove-files`)
- **PASS** bad `interval-cron`
- **PASS** bad `partition-list`
- **PASS** bad `filter-exp`
- **PASS** `parallel` over `max-parallel-scans`
- **PASS** missing `source-cluster`
- **PASS** `file-limit` chunk ceiling
- **PASS** minimal valid cluster

## Local timezone probe

- **Native:** `ok=true`
- **Wasm:** `ok=true`

## What changed vs stdin/stdout-per-call

Instantiating a WASI **command** (`_start`) per admission paid Go runtime init every time (~150 ms p50). The **reactor** calls `_initialize` once, then `alloc` → copy into guest scratch → `validate` → `Memory.Read` result. Same blob, ~6× lower p99.

Guest linear memory for the reactor is capped at **256 MiB** (`4096` pages). A 32 MiB cap aborted inside `mallocgc` during YAML parse (`runtime: unreachable` / mcache refill). Hostile mem-bomb tests still use 32 MiB to prove the limit works.

## Recommendation

**AMBER on size/compile; GREEN on admission latency with reactor ABI.**

| Area | Action |
|------|--------|
| Latency | **GREEN** — ship reactor (`c-shared` + exported `validate`), not per-call `_start` |
| Parity | GREEN — real `ValidateConfiguration` |
| Blob gzip | GREEN (~5 MB) — serve gzipped |
| Blob raw | AMBER (~22 MB). Stubbing ExpFromBase64 or dropping cloud SDKs does not help. See [TRIM.md](TRIM.md). Real trim = stop importing `backup-go/models` from dto/model. |
| CompileModule | AMBER (~3.5 s) — cache by digest on reconcile, not admission |
| Memory | Reactor needs more than 32 MiB guest RAM; set a higher production cap and keep a separate tight cap for sandbox tests |

Do **not** abandon wasm. Do **not** use stdin/stdout WASI command per admission call.

## Reproduce

```bash
./spike/scripts/build.sh
./spike/out/spike-host -root . -out spike/out -results spike/RESULTS.md
go test ./spike/ -run Wasip1 -v
```
