#!/usr/bin/env bash
# Requires a disposable PostgreSQL cluster, including permission to create databases.
set -euo pipefail
: "${AEGISS_INTEGRATION_DSN:?set a PostgreSQL URL for an isolated test cluster}"
tests=(
  TestNativeCLI TestNativeFailures TestM4ExternalJobs TestM4ExternalGuards TestM4ExternalRecovery TestM4ExternalPool
  TestM4MCPClient TestM4Contract TestM4Routing TestM4Native TestM4RecoveryAndDelivery TestM4Bridge
  TestP0HTTPRevisionAndConfirmation TestP0RuntimeRecovery TestP0RevisionSettlementRace TestP0ProjectRecovery TestP0InterruptedApproval TestP0ReplaceGoal TestP0Retry TestP0Recovery TestP0RecoveryPages
  TestP0ConcurrentRevision TestP0CommandAndSourceReceipts TestP0AtomicRevision TestP0ReceiptRecovery TestP0InspectableBashRecovery TestP0InspectableBashSettle TestP0WriteReceiptStillPauses TestP0ToolReceiptDelivery
  TestExplorationSettlementAndControls TestReviewRequiresSeparateCompletedIntent
  TestRestartTerminatedExploration TestMainReviseAndRestartPersistsConstraintsBeforeRuntime TestMainReviseAndRestartHandsWorkBackToPlanner
  TestDomainConcurrentVersionsAndReferences TestRelatedReportSkyDive
  TestObjectiveMissedWindowAndRepeatedDispatch TestObjectiveDeduplicatesFileEvents
  TestGroundedKnowledgeFeedback
  TestExtractionCrossTaskDedupAndMerge TestExtractionMissingDoesNotMeanZero TestMemoryRefinementUsesExistingClaimsAndGapStatus
  TestRelatedReportBoundaries TestDomainLibraryRead TestP15LibraryFailures TestP15DependencyIsolation TestP15DependencyInheritance TestP15DependenciesHTTP TestP15DependencySandbox TestP15DependencyUpgrade
  TestP15ExistingDependencies TestP15ExistingTaskImportsHTTP TestP15ArtifactKinds
  TestP15IntervalPreview TestGlobalRoleModelsWithoutDomains TestGlobalRoleModelMigration TestKnowledgeRecallMigration
  TestWorkerHistoryKeepsArchivedResults TestWorkerHistoryHTTPAfterRevision
  TestTaskTriggerManual TestTaskTriggerSchedule TestTaskTriggerDependencyWithdrawalAndIsolation
  TestContinuousTriggerLifecycleAndHandoff TestContinuousTriggerStopsWhenGoalFulfilled
  TestWorkbenchTaskProjection TestWorkbenchAutomationAndQuarantine TestWorkbenchHTTPCompatibility TestWorkbenchScheduleHTTP
  TestInterruptAuditLegacyResume TestInterruptEventRecoveryAndConcurrency
  TestPauseReportScopeAndLateEvidence TestPauseReportHTTPAndPlannerIsolation
  TestSideEvidenceScopeAndHistory
  TestUnifiedMigrationPreservesResearchReports TestContinuousInheritWithImportedDependency
)
report=$(mktemp)
trap 'rm -- "$report"' EXIT
pattern=$(IFS='|'; echo "${tests[*]}")
go test -race -count=1 -v ./db/runstore ./server/runtime ./internal/execution ./internal/agentrt ./internal/priceworker ./internal/nativeagent -run "^($pattern)$" | tee "$report"
for name in "${tests[@]}"; do
  grep -q "^--- PASS: $name " "$report" || { echo "Missing or skipped integration test: $name" >&2; exit 1; }
done
