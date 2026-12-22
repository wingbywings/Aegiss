#!/usr/bin/env bash
# Fixed local comparison. The installed CLI talks only to a disposable
# loopback model bridge. No model credentials or live pricing are required.
set -euo pipefail
: "${AEGISS_INTEGRATION_DSN:?set a PostgreSQL URL for an isolated test cluster}"
: "${AEGISS_TEST_CLAUDE_BIN:?set an absolute path to a trusted Claude Code executable}"
[[ "$AEGISS_TEST_CLAUDE_BIN" = /* && -x "$AEGISS_TEST_CLAUDE_BIN" ]] || { echo 'Invalid Claude Code executable' >&2; exit 1; }
report=$(mktemp)
trap 'rm -- "$report"' EXIT
go test -count=1 -race -v ./internal/priceworker ./server/runtime -run '^TestM4' | tee "$report"
for name in TestM4Contract TestM4Bridge TestM4MCPClient TestM4Routing TestM4Native TestM4ClaudeCLI TestM4ClaudeComparison TestM4RecoveryAndDelivery; do
  grep -q "^--- PASS: $name " "$report" || { echo "Missing or skipped integration test: $name" >&2; exit 1; }
done
# Repeat without race instrumentation. Compare medians of five batches, each
# with three valid outputs and two deliberately invalid claims.
go test -count=5 -v ./server/runtime -run '^TestM4(Native|ClaudeComparison)$' | tee "$report"
for backend in native claude-code; do
  times=$(awk -v backend="$backend" '/M4 .* samples=/ {for (i=1;i<=NF;i++) if ($i==backend) for (j=i+1;j<=NF;j++) if ($j ~ /^elapsed_ms=/) print substr($j,12)}' "$report" | sort -n)
  [[ $(echo "$times" | grep -c '^[0-9]') = 5 ]] || { echo "Missing metrics: $backend" >&2; exit 1; }
  printf '%s median batch duration (ms) %s\n' "$backend" "$(echo "$times" | sed -n '3p')"
done
