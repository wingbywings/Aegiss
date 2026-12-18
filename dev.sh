#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

./scripts/ensure-browser-worker.sh
exec go run ./cmd/aegiss "$@"
