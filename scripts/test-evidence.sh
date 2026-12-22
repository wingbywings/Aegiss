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
  TestM2ThreePeriodResearch TestM2BaselineConcurrencyAndReject TestM2WithdrawAndCrossDomain
  TestM2FailedReceiptAndRevision TestM2KnowledgeFeedbackAndBackup TestM2HTTPResearchAndIsolation
  TestGroundedKnowledgeFeedback
  TestExtractionCrossTaskDedupAndMerge TestExtractionMissingDoesNotMeanZero TestExtractionResearchObservationStatuses TestMemoryRefinementUsesExistingClaimsAndGapStatus
  TestM2LifecycleGuardsAndReceiptIsolation TestM2ContinuePreview TestDiffResearchRoundingIsStable
  TestM3DSTPreview TestM3ConcurrentSlots TestM3TrialsAndWithdraw TestM3BudgetRace
  TestM3UnknownPriceAndInbox TestM3ApprovalRecovery TestM3OutcomesAndRestore
  TestM3HTTPAndCrashRecovery TestM3MeteredPool TestM3DeadlinesAndEdits TestM3ScheduledDispatch
  TestRelatedReportBoundaries TestDomainLibraryRead TestP15LibraryFailures TestP15DependencyIsolation TestP15DependencyInheritance TestP15DependenciesHTTP TestP15DependencySandbox TestP15DependencyUpgrade
  TestP15ExistingDependencies TestP15ExistingImportUpgrade TestP15ExistingTaskImportsHTTP TestP15ArtifactResearch TestP15ArtifactKinds
  TestWaitingPlanUpgrade TestResearchWaitingForBaseline TestResearchAgentReceipts TestResearchAgentNoFabrication TestResearchAgentToolRepair TestResearchRepairRace TestResearchCorrectionSession
  TestP15IntervalPreview TestP15IntervalReschedule TestP15ResearchTaskTags TestResearchListPageAndDelete
  TestP15PlannerUpgrade TestP15ResearchBrief TestP15ResearchPlanner TestP15PlanningHTTP TestGlobalRoleModelsWithoutDomains TestGlobalRoleModelMigration TestKnowledgeRecallMigration
  TestValidateResearchSnapshotRejectsBadInput TestWorkerHistoryKeepsArchivedResults TestWorkerHistoryHTTPAfterRevision
)
report=$(mktemp)
trap 'rm -- "$report"' EXIT
pattern=$(IFS='|'; echo "${tests[*]}")
go test -race -count=1 -v ./db/runstore ./server/runtime ./internal/execution ./internal/agentrt ./internal/priceworker ./internal/nativeagent -run "^($pattern)$" | tee "$report"
for name in "${tests[@]}"; do
  grep -q "^--- PASS: $name " "$report" || { echo "Missing or skipped integration test: $name" >&2; exit 1; }
done
