# WASM Validator Feasibility Spike

Throwaway feasibility work for the ABS WASM Validator plan. See [RESULTS.md](RESULTS.md) for measured outcomes.

## Quick start

```bash
# From ABS repo root (dev branch)
./spike/scripts/build.sh
./spike/out/spike-host -root . -out spike/out -results spike/RESULTS.md
go test ./spike/ -run Wasip1 -v
```

## Layout

| Path | Purpose |
|------|---------|
| `validator-wasm/validate.go` | Shared `ValidateConfiguration` request/response |
| `validator-wasm/export.go` | WASI reactor exports (`alloc`, `validate`, …) |
| `validator-wasm/native.go` | Native stdin/stdout baseline |
| `host/main.go` + `host/reactor.go` | wazero: long-lived reactor, latency, parity, safety |
| `hostile/` | Command hang, mem bomb, exported hang |
| `scripts/build.sh` | `go build -buildmode=c-shared` for reactor wasm |
| `out/` | Generated binaries (gitignored) |
| `THRESHOLDS.md` | Agreed green/amber/red gates |
| `RESULTS.md` | Spike outcome and recommendation |
| `TRIM.md` | Optional client-go / cloud SDK size investigation |
| `wasip1_build_test.go` | CI guard: validation packages still build for wasip1 |

## Branch

Created as `wasm-validator-spike` off `dev`. Delete after review.
