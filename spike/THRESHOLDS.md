# WASM Validator Spike — Agreed Thresholds

These thresholds gate the go/no-go decision for the full ABS WASM Validator plan.

| Metric | Green | Amber | Red |
|--------|-------|-------|-----|
| p99 latency (warm cache, **reactor** per call) | < 100 ms | 100–300 ms | > 300 ms |
| Blob size (raw) | < 20 MB | 20–50 MB | > 50 MB |
| Blob size (gzip) | < 6 MB | 6–15 MB | > 15 MB |
| Peak memory per instantiation | < 32 MB | 32–64 MB | > 64 MB |
| One-off CompileModule time | < 2 s | 2–5 s | > 5 s |

- **Amber latency:** stdin/stdout WASI command per call is too costly. Use reactor (`-buildmode=c-shared`, exported `validate`, long-lived instance).

**Amber/red blob size** → test trimming `aerospike-client-go/v8` out of the validation closure.

**Red on any metric** → evaluate falling back to declarative contract approach.
