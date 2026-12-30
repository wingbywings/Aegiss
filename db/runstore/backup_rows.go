package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type RecoveryMigration struct {
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
}

type BackupSequence struct {
	Table string `json:"table"`
	Value int64  `json:"value"`
	Used  bool   `json:"used"`
}

type RecoveryCatalog struct {
	BackupInventory
	Migrations []RecoveryMigration `json:"migrations"`
	Tables     []string            `json:"tables"`
	Sequences  []BackupSequence    `json:"sequences,omitempty"`
}

var recoveryTables = strings.Fields(`accounts agent_messages agent_proposals agent_roles agent_sessions agent_trace
 agent_versions api_tokens app_changes approval_requests approval_rules budget_accounts chat_threads conversation_activities conversations credential_redaction_marks custom_tools device_operations
 device_sessions evaluation_reviews evidence_packages evolution_binding_runs evolution_bindings evolution_candidates
 evolution_checks evolution_observed_events evolution_publications evolution_settings evolution_task_bindings
 experiment_baselines experiment_datasets experiment_trials experiments exploration_edges exploration_nodes explorations git_direct_writes git_workspace_files git_workspaces
 inbox_items llm_profile_health llm_profiles llm_records managed_operations managed_runners mcp_audit_log mcp_document_approvals mcp_servers memories memory_contexts memory_curator_events
 memory_proposals memory_rechecks memory_settings memory_uses memory_versions model_calls model_reservations objective_fires
 objective_runs objectives outbox planner_profile_checks planner_profile_switches planner_profiles project_credentials
 project_entities project_entity_links project_entity_versions project_events projects request_keys retention_events
 retention_project_locks run_artifacts run_attempts run_checkpoints run_control_operations run_events run_forks run_inputs
 run_planner_profiles run_role_bindings run_step_dependencies run_steps run_takeovers run_waits runs server_logs side_question_requests side_question_sessions skill_candidates
 skill_reviews source_changes system_settings takeover_inputs task_activities task_constraints task_preferences task_revisions tasks uploads`)

// The v37 recovery build excludes later migrations and their tables.
func init() {
	if _, err := fs.Stat(migrations, "migrations/000097_extension_execution.sql"); err == nil {
		if _, err := fs.Stat(migrations, "migrations/000099_remove_extension_execution.sql"); errors.Is(err, fs.ErrNotExist) {
			recoveryTables = append(recoveryTables, "extension_policies", "extension_runs")
		}
	}
	if _, err := fs.Stat(migrations, "migrations/000096_extension_events.sql"); err == nil {
		recoveryTables = append(recoveryTables, "domain_extensions", "extension_events")
	}
	if _, err := fs.Stat(migrations, "migrations/000095_workbench_triggers.sql"); err == nil {
		recoveryTables = append(recoveryTables, "workbench_triggers")
	}
	if _, err := fs.Stat(migrations, "migrations/000093_git_proposals.sql"); err == nil {
		recoveryTables = append(recoveryTables, "git_proposals")
	}
	if _, err := fs.Stat(migrations, "migrations/000092_artifact_history.sql"); err == nil {
		recoveryTables = append(recoveryTables, "domain_artifact_history")
	}
	if _, err := fs.Stat(migrations, "migrations/000081_knowledge_extraction.sql"); err == nil {
		recoveryTables = append(recoveryTables, "knowledge_extractions")
	}
	if _, err := fs.Stat(migrations, "migrations/000080_report_requirements.sql"); err == nil {
		recoveryTables = append(recoveryTables, "exploration_requirements")
	}
	if _, err := fs.Stat(migrations, "migrations/000079_interrupt_events.sql"); err == nil {
		recoveryTables = append(recoveryTables, "exploration_interrupts")
	}
	if _, err := fs.Stat(migrations, "migrations/000103_pause_reports.sql"); err == nil {
		recoveryTables = append(recoveryTables, "exploration_pauses", "exploration_control_audit")
	}
	if _, err := fs.Stat(migrations, "migrations/000078_proof_gaps.sql"); err == nil {
		recoveryTables = append(recoveryTables, "exploration_proof_gaps")
	}
	if _, err := fs.Stat(migrations, "migrations/000070_research_automation.sql"); err == nil {
		if _, err := fs.Stat(migrations, "migrations/000101_unified_continuous_tasks.sql"); errors.Is(err, fs.ErrNotExist) {
			recoveryTables = append(recoveryTables, "research_plans")
		}
		recoveryTables = append(recoveryTables, "research_fires", "research_call_charges", "research_inbox")
	}
	if _, err := fs.Stat(migrations, "migrations/000068_exploration_evidence.sql"); err == nil {
		recoveryTables = append(recoveryTables, "exploration_revisions", "exploration_attempts", "execution_receipts", "exploration_deliveries")
	}
	if _, err := fs.Stat(migrations, "migrations/000069_continuous_research.sql"); err == nil {
		if _, err := fs.Stat(migrations, "migrations/000101_unified_continuous_tasks.sql"); errors.Is(err, fs.ErrNotExist) {
			recoveryTables = append(recoveryTables, "research_series", "research_periods", "research_versions", "research_baseline_events")
		}
		recoveryTables = append(recoveryTables, "knowledge_feedback")
	}
	if _, err := fs.Stat(migrations, "migrations/000066_domain_mcp_visibility.sql"); err == nil {
		auxiliaryRecoveryTables = append(auxiliaryRecoveryTables, "retired_project_files")
	} else {
		recoveryTables = append(recoveryTables, "task_transfer_notes")
		slices.Sort(recoveryTables)
	}
	if _, err := fs.Stat(migrations, "migrations/000055_approval_attempts.sql"); err == nil {
		recoveryTables = append(recoveryTables, "approval_judge_attempts")
		projectExcludedTables = append(projectExcludedTables, "approval_judge_attempts")
	}
	// The standalone v37 tool must reproduce the original archive order.
	if _, err := fs.Stat(migrations, "migrations/000053_remove_notifications_and_triggers.sql"); errors.Is(err, fs.ErrNotExist) {
		recoveryTables = append(recoveryTables, "channel_callbacks", "channel_deliveries", "notify_channels", "notify_deliveries", "task_triggers", "trigger_history")
		slices.Sort(recoveryTables)
	}
	if _, err := fs.Stat(migrations, "migrations/000038_domains.sql"); err == nil {
		recoveryTables = append(recoveryTables, "domain_profiles", "domain_mcp_calls", "domain_artifacts", "domain_references")
	}
	if _, err := fs.Stat(migrations, "migrations/000039_domain_knowledge.sql"); err == nil {
		recoveryTables = append(recoveryTables, "knowledge_settings", "knowledge_entities", "knowledge_versions", "knowledge_uses")
		auxiliaryRecoveryTables = append(auxiliaryRecoveryTables, "knowledge_live")
	}
	if _, err := fs.Stat(migrations, "migrations/000042_chat_agents.sql"); err == nil {
		recoveryTables = append(recoveryTables, "chat_agents")
	}
	if _, err := fs.Stat(migrations, "migrations/000060_global_approval_rules.sql"); err == nil {
		projectExcludedTables = append(projectExcludedTables, "approval_rules")
	}
	if _, err := fs.Stat(migrations, "migrations/000059_global_skills.sql"); err == nil {
		recoveryTables = append(recoveryTables, "skill_agent_bindings")
		projectExcludedTables = append(projectExcludedTables, "skill_candidates", "skill_reviews", "skill_agent_bindings")
	}
	if _, err := fs.Stat(migrations, "migrations/000058_agent_mcp.sql"); err == nil {
		recoveryTables = append(recoveryTables, "mcp_agent_bindings")
		projectExcludedTables = append(projectExcludedTables, "mcp_agent_bindings")
	}
	if _, err := fs.Stat(migrations, "migrations/000043_global_role_models.sql"); err == nil {
		recoveryTables = append(recoveryTables, "global_role_models")
		projectExcludedTables = append(projectExcludedTables, "global_role_models")
	}
	if _, err := fs.Stat(migrations, "migrations/000046_knowledge_audit.sql"); err == nil {
		recoveryTables = append(recoveryTables, "knowledge_audit_settings", "knowledge_audit_runs", "knowledge_audit_pairs")
	}
}

var projectExcludedTables = strings.Fields(`accounts api_tokens credential_redaction_marks custom_tools llm_profile_health llm_profiles mcp_audit_log mcp_servers project_credentials request_keys server_logs system_settings task_preferences`)

var auxiliaryRecoveryTables = strings.Fields(`auth_sessions runner_invites recovery_hold schema_migrations system_meta
 project_index_documents memory_embedding_chunks knowledge_embeddings`)

func recoveryTableList(project int64) []string {
	if project == 0 {
		return slices.Clone(recoveryTables)
	}
	return slices.DeleteFunc(slices.Clone(recoveryTables), func(table string) bool { return slices.Contains(projectExcludedTables, table) })
}

// ReadRecovery holds the data catalog and logical exports at one MVCC snapshot.
// The packer consumes readTable synchronously while the transaction is open.
func ReadRecovery(ctx context.Context, dsn string, project int64, pack func(RecoveryCatalog, func(string, func([]byte) error) error) error) error {
	pool, err := aegissPool(dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	inventory, err := backupInventoryTx(ctx, tx, project)
	if err != nil {
		return err
	}
	catalog := RecoveryCatalog{BackupInventory: inventory, Tables: recoveryTableList(project)}
	versions, err := recoveryMigrations(ctx, tx)
	if err != nil {
		return err
	}
	catalog.Migrations = versions
	if err := validateRecoveryCatalog(catalog); err != nil {
		return err
	}
	if err := checkRecoveryTables(ctx, tx); err != nil {
		return err
	}
	if project == 0 {
		if catalog.Sequences, err = recoverySequences(ctx, tx); err != nil {
			return err
		}
	}
	columns, err := recoveryColumns(ctx, tx)
	if err != nil {
		return err
	}
	if err := pack(catalog, func(table string, emit func([]byte) error) error {
		if !slices.Contains(catalog.Tables, table) {
			return errors.New("table is outside the backup scope")
		}
		return exportRecoveryTable(ctx, tx, project, table, columns[table], emit)
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func recoveryMigrations(ctx context.Context, tx *sql.Tx) ([]RecoveryMigration, error) {
	rows, err := tx.QueryContext(ctx, `SELECT version,checksum FROM public.schema_migrations ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecoveryMigration
	for rows.Next() {
		var row RecoveryMigration
		if err := rows.Scan(&row.Version, &row.SHA256); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func validateRecoveryCatalog(catalog RecoveryCatalog) error {
	paths, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	if catalog.Product != "aegiss" || catalog.ProjectID < 0 || catalog.Version != len(paths) ||
		len(catalog.Migrations) != len(paths) || !slices.Equal(catalog.Tables, recoveryTableList(catalog.ProjectID)) {
		return errors.New("backup schema version or table catalog is incompatible with this build")
	}
	for index, path := range paths {
		body, err := migrations.ReadFile(path)
		if err != nil {
			return err
		}
		manifest := catalog.Migrations[index]
		if manifest.Version != index+1 || manifest.SHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) {
			return errors.New("backup migration checksum differs from this build")
		}
	}
	return nil
}

func checkRecoveryTables(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT n.nspname,c.relname FROM pg_catalog.pg_class c
	 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname NOT LIKE 'pg\_%'
	 AND n.nspname<>'information_schema' AND c.relkind IN ('r','p','f','m','v')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table string
		if err := rows.Scan(&schema, &table); err != nil {
			return err
		}
		if schema != "public" || (!slices.Contains(recoveryTables, table) && !slices.Contains(auxiliaryRecoveryTables, table)) {
			return fmt.Errorf("backup has no scope policy for database relation %s.%s", schema, table)
		}
	}
	return rows.Err()
}

func recoveryTableName(table string) string { return pgx.Identifier{"public", table}.Sanitize() }

func exportRecoveryTable(ctx context.Context, tx *sql.Tx, project int64, table string, columns []recoveryColumn, emit func([]byte) error) error {
	selection, where := recoveryProjection(table, project != 0)
	var missing []string
	for _, column := range columns {
		if column.JSON {
			missing = append(missing, "CASE WHEN t."+pgx.Identifier{column.Name}.Sanitize()+" IS NULL THEN "+quoteRecoveryColumn(column.Name)+" END")
		}
	}
	if len(missing) != 0 {
		selection = "(" + selection + ") - array_remove(ARRAY[" + strings.Join(missing, ",") + "]::text[],NULL)"
	}
	query := `SELECT ` + selection + ` FROM ` + recoveryTableName(table) + ` t` + where
	var args []any
	if project != 0 {
		args = append(args, project)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("export %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := emit(raw); err != nil {
			return err
		}
	}
	return rows.Err()
}

type recoveryColumn struct {
	Name string
	JSON bool
}

func quoteRecoveryColumn(name string) string { return "'" + strings.ReplaceAll(name, "'", "''") + "'" }

func recoveryColumns(ctx context.Context, tx *sql.Tx) (map[string][]recoveryColumn, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.relname,a.attname,a.atttypid IN ('pg_catalog.json'::regtype,'pg_catalog.jsonb'::regtype)
	 FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class t ON t.oid=a.attrelid
	 JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace
	 WHERE n.nspname='public' AND t.relkind='r' AND a.attnum>0 AND NOT a.attisdropped ORDER BY t.relname,a.attnum`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := make(map[string][]recoveryColumn)
	for rows.Next() {
		var name string
		var col recoveryColumn
		if err := rows.Scan(&name, &col.Name, &col.JSON); err != nil {
			return nil, err
		}
		columns[name] = append(columns[name], col)
	}
	return columns, rows.Err()
}

func recoveryProjection(table string, project bool) (selection, where string) {
	selection = `to_jsonb(t)`
	if !project {
		return selection, ""
	}
	where = ` WHERE t.project_id=$1`
	switch table {
	case "notify_deliveries":
		where = ` WHERE EXISTS (SELECT 1 FROM public.notify_channels c WHERE c.id=t.channel_id AND c.project_id=$1)`
	case "trigger_history":
		where = ` WHERE EXISTS (SELECT 1 FROM public.task_triggers g WHERE g.id=t.trigger_id AND g.project_id=$1)`
	case "projects":
		where = ` WHERE t.id=$1`
	case "outbox":
		where = ` WHERE EXISTS (SELECT 1 FROM public.run_events e WHERE e.id=t.event_id AND e.project_id=$1)`
	case "evolution_publications":
		where = ` WHERE t.source_project=$1`
	case "evolution_bindings":
		selection += ` || CASE WHEN EXISTS(SELECT 1 FROM public.evolution_publications p WHERE p.id=t.publication_id AND p.source_project<>$1)
		  THEN jsonb_build_object('publication_id',NULL,'revoked',true) ELSE '{}'::jsonb END`
	case "model_reservations":
		where += ` AND EXISTS (SELECT 1 FROM public.budget_accounts b WHERE b.id=t.account_id AND b.project_id=$1)`
	case "run_waits":
		selection += ` || CASE WHEN EXISTS(SELECT 1 FROM public.budget_accounts b WHERE b.id=t.account_id AND b.project_id IS NULL)
		  THEN jsonb_build_object('account_id',NULL) ELSE '{}'::jsonb END`
	case "managed_runners":
		selection += ` || jsonb_build_object('token_hash','\x'||encode(sha256(gen_random_uuid()::text::bytea),'hex'),
		  'revoked_at',coalesce(t.revoked_at,clock_timestamp()))`
	case "domain_extensions":
		selection += ` || jsonb_build_object('enabled',false,'token_hash',NULL)`
	case "run_control_operations":
		selection += ` || jsonb_build_object('binding_digest',NULL,'expires_at',NULL,'decided_by',NULL,'decided_at',NULL)`
		where += ` AND t.state='applied'`
	case "mcp_document_approvals":
		where += ` AND t.state NOT IN ('prepared','dispatched')`
	case "git_direct_writes":
		selection += ` || jsonb_build_object('token',gen_random_uuid()::text, 'state',CASE t.state
		  WHEN 'dispatched' THEN 'unknown' WHEN 'prepared' THEN 'revoked' ELSE t.state END)`
	case "device_operations":
		selection += ` || jsonb_build_object('owner','\x'||encode(sha256(gen_random_uuid()::text::bytea),'hex'))`
	case "run_takeovers":
		selection += ` || jsonb_build_object('holder','\x'||encode(sha256(gen_random_uuid()::text::bytea),'hex'),
		  'released_at',coalesce(t.released_at,clock_timestamp()))`
	case "exploration_pauses", "exploration_control_audit", "exploration_revisions", "exploration_requirements", "exploration_interrupts", "exploration_proof_gaps", "exploration_attempts", "execution_receipts", "exploration_deliveries", "exploration_nodes", "exploration_edges", "task_constraints", "task_activities":
		where = ` WHERE EXISTS (SELECT 1 FROM public.explorations e WHERE e.id=t.exploration_id AND e.project_id=$1)`
	case "conversations", "chat_agents":
		selection += ` || jsonb_build_object('llm_profile_id',NULL)`
	case "conversation_activities":
		where = ` WHERE EXISTS (SELECT 1 FROM public.conversations c WHERE c.id=t.conversation_id AND c.project_id=$1)`
	case "side_question_sessions":
		where = ` WHERE (EXISTS (SELECT 1 FROM public.conversations c WHERE c.id=t.conversation_id AND c.project_id=$1) OR EXISTS (SELECT 1 FROM public.explorations e WHERE e.id=t.exploration_id AND e.project_id=$1))`
	case "side_question_requests":
		where = ` WHERE EXISTS (SELECT 1 FROM public.side_question_sessions s LEFT JOIN public.conversations c ON c.id=s.conversation_id LEFT JOIN public.explorations e ON e.id=s.exploration_id WHERE s.session_key=t.session_key AND (c.project_id=$1 OR e.project_id=$1))`
	}
	return selection, where
}

func recoverySequences(ctx context.Context, tx *sql.Tx) ([]BackupSequence, error) {
	identities, err := recoveryIdentities(ctx, tx)
	if err != nil {
		return nil, err
	}
	result := make([]BackupSequence, 0, len(identities))
	for _, id := range identities {
		s := BackupSequence{Table: id.Table}
		if err := tx.QueryRowContext(ctx, `SELECT last_value,is_called FROM `+recoveryTableName(id.Sequence)).Scan(&s.Value, &s.Used); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, nil
}

type recoveryIdentity struct{ Table, Column, Sequence string }

func recoveryIdentities(ctx context.Context, tx *sql.Tx) ([]recoveryIdentity, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.relname,a.attname,s.relname FROM pg_catalog.pg_depend d
	 JOIN pg_catalog.pg_class t ON t.oid=d.refobjid JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace
	 JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=d.refobjsubid
	 JOIN pg_catalog.pg_class s ON s.oid=d.objid AND s.relkind='S'
	 WHERE n.nspname='public' AND d.classid='pg_catalog.pg_class'::regclass AND d.refclassid='pg_catalog.pg_class'::regclass
	 AND d.deptype='i' AND a.attidentity<>'' ORDER BY t.relname,a.attname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []recoveryIdentity
	for rows.Next() {
		var id recoveryIdentity
		if err := rows.Scan(&id.Table, &id.Column, &id.Sequence); err != nil {
			return nil, err
		}
		if slices.Contains(recoveryTables, id.Table) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}
