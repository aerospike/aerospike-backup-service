#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${ROOT}/spike/out"
mkdir -p "${OUT}"

cd "${ROOT}"

echo "=== Confirm reactor wasm build without git submodule init ==="
if GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o "${OUT}/validator.wasm" ./spike/validator-wasm/ 2>&1; then
  echo "wasm reactor build: OK (no submodules required)"
else
  echo "wasm reactor build: FAILED"
  exit 1
fi

echo "=== Native validator ==="
go build -o "${OUT}/validator-native" ./spike/validator-wasm/

echo "=== Stripped reactor wasm ==="
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -ldflags="-s -w" -o "${OUT}/validator-stripped.wasm" ./spike/validator-wasm/

echo "=== Hostile modules ==="
GOOS=wasip1 GOARCH=wasm go build -ldflags="-s -w" -o "${OUT}/hostile-loop.wasm" ./spike/hostile/infinite-loop/
GOOS=wasip1 GOARCH=wasm go build -ldflags="-s -w" -o "${OUT}/hostile-mem.wasm" ./spike/hostile/mem-bomb/
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -ldflags="-s -w" -o "${OUT}/hostile-export.wasm" ./spike/hostile/infinite-export/

echo "=== Sizes ==="
for f in validator.wasm validator-stripped.wasm validator-native hostile-loop.wasm hostile-mem.wasm hostile-export.wasm; do
  if [[ -f "${OUT}/${f}" ]]; then
    raw=$(wc -c < "${OUT}/${f}" | tr -d ' ')
    gz=$(gzip -c "${OUT}/${f}" | wc -c | tr -d ' ')
    printf "%-24s raw=%10s bytes  gzip=%10s bytes\n" "${f}" "${raw}" "${gz}"
  fi
done

echo "=== Host harness ==="
(cd "${ROOT}/spike/host" && go build -o "${OUT}/spike-host" .)

echo "Build complete. Binaries in ${OUT}/"
