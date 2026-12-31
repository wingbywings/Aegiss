package runstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// DeletionScope includes every runtime, even those outside the paged UI lists.
type DeletionScope struct {
	Project                     int64
	WholeProject                bool
	Explorations, Conversations []int64
}

type DeletionHooks struct {
	Stop      func(DeletionScope) error
	ReadSkill func(path string, upload ProjectUpload) ([]byte, error)
	Stage     func(DeletionScope) error
}

type DeletionBlocker struct {
	Task int64 `json:"task_id"`
	Run  int64 `json:"run_id,omitempty"` // Only legacy runs use a separate ID.
}

type DeletionBlockers []DeletionBlocker

func (b DeletionBlockers) Error() string { return "stop running tasks before deletion" }
func (b DeletionBlockers) Unwrap() error { return ErrAegissConflict }

// The task index is paged and worker counts can be zero while a planner is
// still active. Use the persisted lifecycle, including legacy runs.
func (s *AegissStore) ProjectDeletionBlockers(ctx context.Context, project int64) (DeletionBlockers, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	return projectDeletionBlockers(ctx, s.pool, project)
}

func projectDeletionBlockers(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, project int64) (DeletionBlockers, error) {
	rows, err := q.QueryContext(ctx, `SELECT id AS task_id,0::bigint AS run_id FROM public.explorations WHERE project_id=$1 AND status='open'
		UNION SELECT task_id,id FROM public.runs WHERE project_id=$1 AND state NOT IN ('completed','failed','cancelled','partial')
		ORDER BY run_id,task_id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	blockers := DeletionBlockers{}
	for rows.Next() {
		var b DeletionBlocker
		if err := rows.Scan(&b.Task, &b.Run); err != nil {
			return nil, err
		}
		blockers = append(blockers, b)
	}
	return blockers, rows.Err()
}

// DeleteExploration keeps independently published domain documents and memory,
// including references from other tasks. Detach both parts of a fact's source.
func (s *AegissStore) DeleteExploration(ctx context.Context, id int64, hooks DeletionHooks) error {
	var project int64
	var status string
	if err := s.pool.QueryRowContext(ctx, "SELECT project_id,status FROM public.explorations WHERE id=$1", id).Scan(&project, &status); err != nil {
		return err
	}
	if status == "open" {
		return DeletionBlockers{{Task: id}}
	}
	scope := DeletionScope{Project: project, Explorations: []int64{id}}
	if err := hooks.Stop(scope); err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT status FROM public.explorations WHERE id=$1 AND project_id=$2 FOR UPDATE", id, project).Scan(&status); err != nil {
		return err
	}
	if status == "open" {
		return DeletionBlockers{{Task: id}}
	}
	// A parent with surviving executions also owns their accounting and history.
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass('public.workbench_triggers') IS NOT NULL").Scan(&installed); err != nil {
		return err
	}
	if installed {
		var busy bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.workbench_triggers g LEFT JOIN public.research_fires f ON f.trigger_id=g.id WHERE g.root_id=$1 AND ((g.kind<>'manual' AND g.enabled) OR (f.exploration_id IS NOT NULL AND NOT f.in_place)))`, id).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return ErrAegissConflict
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM public.workbench_triggers WHERE root_id=$1", id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM public.research_fires WHERE exploration_id=$1 AND NOT in_place", id); err != nil {
			return err
		}
	}
	if err := deleteOptionalExplorationResearch(ctx, tx, id); err != nil {
		return err
	}
	for _, query := range []string{
		"DELETE FROM public.knowledge_uses WHERE exploration_id=$1",
		// Detaching a dismissed fact must not make an invalid memory eligible for recall.
		`UPDATE public.knowledge_versions k SET source_task=NULL,source_node=NULL,
			state=CASE WHEN state='verified' AND source_node IS NOT NULL AND NOT EXISTS
				(SELECT FROM public.exploration_nodes WHERE id=k.source_node AND kind='fact' AND state='confirmed')
				THEN 'withdrawn' ELSE state END WHERE source_task=$1`,
		"UPDATE public.domain_artifacts SET source_task=NULL WHERE source_task=$1",
		"DELETE FROM public.domain_mcp_calls WHERE exploration_id=$1",
		"DELETE FROM public.approval_judge_attempts WHERE exploration_id=$1",
		"DELETE FROM public.llm_records WHERE starts_with(session_id,'exp'||$1::bigint||'-')",
		"DELETE FROM public.explorations WHERE id=$1",
	} {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	if err := hooks.Stage(scope); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) DeleteProject(ctx context.Context, id int64, revision int, hooks DeletionHooks) error {
	scope := DeletionScope{Project: id, WholeProject: true, Explorations: []int64{}, Conversations: []int64{}}
	var current int
	if err := s.pool.QueryRowContext(ctx, "SELECT revision FROM public.projects WHERE id=$1", id).Scan(&current); err != nil {
		return err
	}
	if revision != 0 && revision != current {
		return ErrAegissStale
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,true FROM public.explorations WHERE project_id=$1
		UNION ALL SELECT id,false FROM public.conversations WHERE project_id=$1`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var child int64
		var task bool
		if err := rows.Scan(&child, &task); err != nil {
			return err
		}
		if task {
			scope.Explorations = append(scope.Explorations, child)
		} else {
			scope.Conversations = append(scope.Conversations, child)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Check before cancelling any chat or touching workspaces. Join remaining
	// turns before acquiring row locks needed by their final writes.
	if blockers, err := projectDeletionBlockers(ctx, s.pool, id); err != nil {
		return err
	} else if len(blockers) > 0 {
		return blockers
	}
	if err := hooks.Stop(scope); err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM public.projects WHERE id=$1 FOR UPDATE", id).Scan(&locked); err != nil {
		return err
	}
	if locked != current {
		return ErrAegissStale
	}
	// Lock parents against new children and recheck after concurrent resumes,
	// including the case where the confirmation dialog was already open.
	for _, table := range []string{"explorations", "tasks", "runs"} {
		if _, err := tx.ExecContext(ctx, "SELECT id FROM public."+table+" WHERE project_id=$1 ORDER BY id FOR UPDATE", id); err != nil {
			return err
		}
	}
	if blockers, err := projectDeletionBlockers(ctx, tx, id); err != nil {
		return err
	} else if len(blockers) > 0 {
		return blockers
	}
	var changed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.explorations WHERE project_id=$1 AND NOT (id=ANY($2::bigint[])))
		OR EXISTS(SELECT FROM public.conversations WHERE project_id=$1 AND NOT (id=ANY($3::bigint[])))`,
		id, scope.Explorations, scope.Conversations).Scan(&changed); err != nil {
		return err
	}
	if changed {
		return ErrAegissConflict
	}
	if err := preserveSharedSkills(ctx, tx, id, hooks); err != nil {
		return err
	}
	if err := deleteProjectRows(ctx, tx, id); err != nil {
		return err
	}
	if err := hooks.Stage(scope); err != nil {
		return err
	}
	return tx.Commit()
}

// Pre-v59 packages can still depend on a project upload. Move verified bytes
// into the global catalog before removing the original upload.
func preserveSharedSkills(ctx context.Context, tx *sql.Tx, id int64, hooks DeletionHooks) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT u.id,u.path,u.sha256,u.size_bytes FROM public.uploads u
		JOIN public.skill_candidates s ON s.upload_id=u.id WHERE u.project_id=$1`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	type source struct {
		ProjectUpload
		path string
	}
	var sources []source
	for rows.Next() {
		var item source
		if err := rows.Scan(&item.ID, &item.path, &item.SHA256, &item.Size); err != nil {
			return err
		}
		sources = append(sources, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range sources {
		data, err := hooks.ReadSkill(item.path, item.ProjectUpload)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.skill_candidates SET archive=$2,upload_id=NULL
			WHERE upload_id=$1 AND archive_sha256=encode(sha256($2::bytea),'hex')`, item.ID, data); err != nil {
			return err
		}
	}
	return nil
}

// Most ReAct tables cascade from projects. Earlier run, experiment and
// workbench tables have restrictive FKs, including two bidirectional links.
// Keep the list explicit so an unrelated table can never be swept by name.
const projectDeleteOrder = `
	knowledge_feedback knowledge_audit_settings knowledge_uses knowledge_versions domain_references
	research_baseline_events research_periods research_versions research_series
	evolution_checks evolution_candidates evolution_observed_events evolution_settings
	experiment_trials experiment_baselines experiments experiment_datasets
	memory_rechecks memory_proposals memory_curator_events memory_uses memory_contexts memory_versions memories memory_settings
	app_changes source_changes git_direct_writes git_workspace_files git_workspaces
	project_entity_links project_entity_versions project_entities
	objective_fires objective_runs objectives project_events
	device_operations device_sessions managed_operations managed_runners runner_invites
	model_reservations model_calls run_waits budget_accounts
	agent_messages agent_proposals agent_trace agent_sessions run_role_bindings agent_versions agent_roles
	run_planner_profiles planner_profile_switches planner_profile_checks planner_profiles
	evaluation_reviews evidence_packages takeover_inputs run_takeovers run_forks run_checkpoints
	inbox_items retention_events retention_project_locks run_artifacts run_attempts run_step_dependencies run_steps
	run_inputs run_control_operations run_events runs task_revisions tasks uploads
	chat_threads credential_redaction_marks project_credentials mcp_document_approvals request_keys`

func deleteProjectRows(ctx context.Context, tx *sql.Tx, id int64) error {
	for _, table := range []string{"workbench_triggers", "project_index_documents", "memory_embedding_chunks"} {
		var installed bool
		if err := tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+table).Scan(&installed); err != nil {
			return err
		}
		if installed {
			if _, err := tx.ExecContext(ctx, "DELETE FROM public."+table+" WHERE project_id=$1", id); err != nil {
				return err
			}
		}
	}
	for _, query := range []string{
		`DELETE FROM public.request_keys WHERE project_id IS NULL AND action='create-project' AND effect_id=$1`,
		`DELETE FROM public.system_settings WHERE key='react_skill_usage:'||$1::bigint`,
		`DELETE FROM public.approval_judge_attempts WHERE project_id=$1 OR exploration_id IN (SELECT id FROM public.explorations WHERE project_id=$1)
			OR conversation_id IN (SELECT id FROM public.conversations WHERE project_id=$1)`,
		`DELETE FROM public.domain_mcp_calls WHERE project_id IS NULL AND (exploration_id IN (SELECT id FROM public.explorations WHERE project_id=$1)
			OR conversation_id IN (SELECT id FROM public.conversations WHERE project_id=$1))`,
		`DELETE FROM public.llm_records WHERE project_id IS NULL AND
			(split_part(session_id,'-',1) IN (SELECT 'exp'||id FROM public.explorations WHERE project_id=$1)
			OR session_id IN (SELECT 'conv-'||id FROM public.conversations WHERE project_id=$1))`,
		`DELETE FROM public.outbox WHERE event_id IN (SELECT id FROM public.run_events WHERE project_id=$1)`,
		`UPDATE public.runs SET parent_checkpoint_id=NULL WHERE project_id=$1 AND parent_checkpoint_id IS NOT NULL`,
		`UPDATE public.experiment_baselines SET source_trial=NULL WHERE project_id=$1 AND source_trial IS NOT NULL`,
		// An empty MCP scope grants access everywhere. Never widen a restricted service.
		`DELETE FROM public.mcp_servers WHERE project_ids=jsonb_build_array($1::bigint)`,
		`UPDATE public.mcp_servers SET project_ids=(SELECT jsonb_agg(v) FROM jsonb_array_elements(project_ids) v WHERE v<>to_jsonb($1::bigint)),
			stamp=gen_random_uuid(),updated_at=now() WHERE project_ids @> jsonb_build_array($1::bigint)`,
		// Unlink consumers of this domain's publications, leaving their tasks and runs intact.
		`DELETE FROM public.evolution_binding_runs WHERE project_id=$1 OR binding_id IN
			(SELECT b.id FROM public.evolution_bindings b JOIN public.evolution_publications p ON p.id=b.publication_id WHERE source_project=$1)`,
		`DELETE FROM public.evolution_task_bindings WHERE project_id=$1 OR binding_id IN
			(SELECT b.id FROM public.evolution_bindings b JOIN public.evolution_publications p ON p.id=b.publication_id WHERE source_project=$1)`,
		`DELETE FROM public.evolution_bindings WHERE project_id=$1 OR publication_id IN (SELECT id FROM public.evolution_publications WHERE source_project=$1)`,
		`DELETE FROM public.evolution_publications WHERE source_project=$1`,
	} {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	var researchPresent bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass('public.research_series') IS NOT NULL").Scan(&researchPresent); err != nil {
		return err
	}
	if researchPresent {
		if _, err := tx.ExecContext(ctx, "UPDATE public.research_series SET baseline_version_id=NULL WHERE project_id=$1", id); err != nil {
			return err
		}
	}
	for _, table := range strings.Fields(projectDeleteOrder) {
		var present bool
		if err := tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+table).Scan(&present); err != nil {
			return err
		}
		if !present {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM public."+table+" WHERE project_id=$1", id); err != nil {
			return fmt.Errorf("delete %s: %w", table, err)
		}
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM public.projects WHERE id=$1", id)
	return err
}

func deleteOptionalExplorationResearch(ctx context.Context, tx *sql.Tx, id int64) error {
	for _, item := range []struct{ table, query string }{
		{"knowledge_feedback", "DELETE FROM public.knowledge_feedback WHERE exploration_id=$1"},
		{"research_periods", "UPDATE public.research_periods SET exploration_id=NULL WHERE exploration_id=$1"},
		{"research_versions", "UPDATE public.research_versions SET exploration_id=NULL WHERE exploration_id=$1"},
	} {
		var present bool
		if err := tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+item.table).Scan(&present); err != nil {
			return err
		}
		if !present {
			continue
		}
		if _, err := tx.ExecContext(ctx, item.query, id); err != nil {
			return err
		}
	}
	return nil
}
