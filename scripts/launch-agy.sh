#!/bin/sh
# Thin convenience wrapper: `scripts/launch-agy.sh` == `deepseek-agy launch`.
# The API key does not need to be exported when it was stored with `deepseek-agy auth login`.
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

# 1. A binary built in this checkout is the freshest thing to run.
if [ -x "$ROOT/deepseek-agy" ]; then
  exec "$ROOT/deepseek-agy" launch "$@"
fi

# 2. An installed binary on PATH.
if command -v deepseek-agy >/dev/null 2>&1; then
  exec deepseek-agy launch "$@"
fi

# 3. Build straight from source without installing anything.
if command -v go >/dev/null 2>&1; then
  cd "$ROOT"
  exec go run ./cmd/deepseek-agy launch "$@"
fi

echo "error: deepseek-agy not found; run 'make install' or 'go build ./cmd/deepseek-agy'" >&2
exit 1
