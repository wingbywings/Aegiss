package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

// SkillDeleteConflict identifies a dependency without returning task content.
type SkillDeleteConflict struct {
	Code      string
	Reference string
}

func (e *SkillDeleteConflict) Error() string { return e.Code }

// New pins and removal must coordinate even though task definitions are JSON.
// A valid step's skill must match the definition's top-level pin.
func lockTaskSkill(ctx context.Context, tx *sql.Tx, definition json.RawMessage) error {
	var d struct {
		Skill *struct {
			ID string `json:"id"`
		} `json:"skill"`
	}
	if json.Unmarshal(definition, &d) != nil {
		return ErrAegissConflict
	}
	if d.Skill == nil {
		return nil
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.skill_candidates
        WHERE id::text=$1 AND merged_into IS NULL FOR KEY SHARE`, d.Skill.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissConflict
	}
	return err
}

func (s *AegissStore) DeleteSkillCandidate(ctx context.Context, id, revision int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize catalog edits/imports while checking reverse manifest references.
	if _, err = tx.ExecContext(ctx, `LOCK TABLE public.skill_candidates IN EXCLUSIVE MODE`); err != nil {
		return err
	}
	item, err := scanSkillCandidate(tx.QueryRowContext(ctx, `SELECT `+skillFields+`
        FROM public.skill_candidates WHERE id=$1 AND merged_into IS NULL FOR UPDATE`, id))
	if err != nil {
		return err
	}
	if item.Builtin {
		return &SkillDeleteConflict{Code: "builtin_skill_readonly"}
	}
	if item.ReviewRevision != revision {
		return ErrAegissStale
	}

	// SaveSkillSelection obtains a shared row lock before adding a grant.
	var bound, merged bool
	if err = tx.QueryRowContext(ctx, `SELECT
        EXISTS (SELECT FROM public.skill_agent_bindings WHERE skill_id=$1),
        EXISTS (SELECT FROM public.skill_candidates WHERE merged_into=$1)`, id).Scan(&bound, &merged); err != nil {
		return err
	}
	if bound {
		return &SkillDeleteConflict{Code: "skill_bound"}
	}
	if merged {
		return &SkillDeleteConflict{Code: "skill_merged"}
	}

	var ref string
	err = tx.QueryRowContext(ctx, `
        SELECT (c.manifest->>'name') || ' #' || c.id
        FROM public.skill_candidates c, jsonb_array_elements(NULLIF(c.manifest->'requires','null'::jsonb)) dep
        WHERE c.merged_into IS NULL AND c.id<>$1 AND dep->>'kind'='skill' AND dep->>'name'=$2
          AND coalesce(dep->>'version','') IN ('',$3)
          AND coalesce(dep->>'sha256','') IN ('',$4)
        ORDER BY c.id LIMIT 1`, id, item.Manifest.Name, item.Manifest.Version, item.SHA256).Scan(&ref)
	if err == nil {
		return &SkillDeleteConflict{Code: "skill_required", Reference: ref}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	// Archived tasks can be restored. Superseded revisions only hold a live
	// dependency when an unfinished run or a checkpoint still pins them.
	err = tx.QueryRowContext(ctx, `
        SELECT t.id::text FROM public.tasks t
        JOIN public.task_revisions v ON (v.project_id,v.task_id)=(t.project_id,t.id)
        WHERE t.deleted_at IS NULL AND v.definition #>> '{skill,id}'=$1
        AND (t.revision=v.revision OR EXISTS (
            SELECT FROM public.runs r WHERE (r.project_id,r.task_id,r.task_revision)=(v.project_id,v.task_id,v.revision)
            AND (r.state NOT IN ('completed','partial','failed','cancelled')
              OR EXISTS (SELECT FROM public.run_checkpoints cp WHERE cp.run_id=r.id))))
        ORDER BY t.id LIMIT 1`, strconv.FormatInt(id, 10)).Scan(&ref)
	if err == nil {
		return &SkillDeleteConflict{Code: "skill_pinned", Reference: ref}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	// Remove only this package and its owned reviews, never the source upload,
	// task history, agent traces or another version with the same name.
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.skill_reviews WHERE skill_id=$1`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.skill_candidates WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit()
}
