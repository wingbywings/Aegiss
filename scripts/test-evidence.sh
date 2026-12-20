#!/usr/bin/env bash
# Requires a disposable PostgreSQL cluster, including permission to create databases.
set -euo pipefail
: "${AEGISS_INTEGRATION_DSN:?set a PostgreSQL URL for an isolated test cluster}"
tests=(
  TestP0HTTPRevisionAndConfirmation TestP0RuntimeRecovery TestP0RevisionSettlementRace TestP0ProjectRecovery TestP0InterruptedApproval TestP0ReplaceGoal TestP0Retry TestP0Recovery TestP0RecoveryPages
  TestP0ConcurrentRevision TestP0CommandAndSourceReceipts TestP0AtomicRevision TestP0ReceiptRecovery TestP0ToolReceiptDelivery
  TestExplorationSettlementAndControls TestReviewRequiresSeparateCompletedIntent
  TestRestartTerminatedExploration TestMainReviseAndRestartPersistsConstraintsBeforeRuntime TestMainReviseAndRestartHandsWorkBackToPlanner
  TestDomainConcurrentVersionsAndReferences TestRelatedReportSkyDive
  TestObjectiveMissedWindowAndRepeatedDispatch TestObjectiveDeduplicatesFileEvents
)
report=$(mktemp)
trap 'rm -- "$report"' EXIT
pattern=$(IFS='|'; echo "${tests[*]}")
go test -race -count=1 -v ./db/runstore ./server/runtime ./internal/execution -run "^($pattern)$" | tee "$report"
for name in "${tests[@]}"; do
  grep -q "^--- PASS: $name " "$report" || { echo "Missing or skipped integration test: $name" >&2; exit 1; }
done
