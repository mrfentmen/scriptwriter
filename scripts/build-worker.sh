#!/usr/bin/env bash
# Builds the Cloudflare Worker bundle from the Go source.
#   scripts/build-worker.sh
# Produces build/worker.mjs + build/wasm_exec.js + build/app.wasm.
#
# TinyGo is required: the standard Go wasm build is ~16 MB (3.9 MB gzipped),
# over the free plan's 3 MiB script limit, and boots too slowly for the free
# plan's 10 ms per-request CPU limit. TinyGo produces a ~2.5 MB binary (875 KB
# gzipped) that boots in ~1 ms, and the Durable Object hosts it with a 30 s
# CPU budget per request.
set -euo pipefail
cd "$(dirname "$0")/.."

# Ensure TinyGo has the reflect patches the app needs (idempotent). The
# default TINYGO_ROOT is /tmp/tinygo; scripts/patch-tinygo.sh documents what
# they are and why. See also .tools/tinygo (the wrapper below).
TINYGO_ROOT="${TINYGO_ROOT:-/tmp/tinygo}"
if [ -d "$TINYGO_ROOT/src/reflect" ]; then
  bash scripts/patch-tinygo.sh "$TINYGO_ROOT"
fi

# Generate the Go wasm glue (build/wasm_exec.js + default worker shims). The
# tinygo mode generates the matching wasm_exec.js for TinyGo-built binaries.
go run github.com/syumai/workers/cmd/workers-assets-gen -mode=tinygo

# Compile the app for Workers. -no-debug drops DWARF, keeping the binary small.
# Prefer the project-local .tools/tinygo (a symlink) over a PATH install.
TINYGO=${TINYGO:-$(command -v tinygo || echo ./.tools/tinygo)}
"$TINYGO" build -target wasm -no-debug -o build/app.wasm .

# Our DO-based entrypoint (front worker + ScriptWriter Durable Object).
cp worker/worker.mjs build/worker.mjs

echo "worker bundle built:"
ls -lh build/worker.mjs build/wasm_exec.js build/app.wasm
