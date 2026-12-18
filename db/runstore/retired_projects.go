package runstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
)

// Called during v66, before scheduling or resuming any work. Unlike manual
// deletion, this also removes unfinished tasks in retired spaces.
func retireProjects(ctx context.Context, tx *sql.Tx, readSkill SkillUploadReader) error {
	rows, err := tx.QueryContext(ctx, "SELECT project_id FROM public.retired_project_files ORDER BY project_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		hooks := DeletionHooks{ReadSkill: func(path string, upload ProjectUpload) ([]byte, error) {
			if readSkill == nil {
				return nil, errors.New("legacy shared skill requires workspace access")
			}
			return readSkill(id, path, upload)
		}}
		if err := preserveSharedSkills(ctx, tx, id, hooks); err != nil {
			return err
		}
		if err := deleteProjectRows(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// DrainRetiredProjects runs only after workspace binding. Keep pending IDs
// across restarts until their files and sandboxes have been cleaned.
func (s *AegissStore) DrainRetiredProjects(ctx context.Context, clean func(DeletionScope) error) error {
	types := pgtype.NewMap()
	for {
		scope := DeletionScope{WholeProject: true}
		err := s.pool.QueryRowContext(ctx, `SELECT project_id, explorations, conversations
			FROM public.retired_project_files ORDER BY project_id LIMIT 1`).
			Scan(&scope.Project, types.SQLScanner(&scope.Explorations), types.SQLScanner(&scope.Conversations))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = clean(scope); err != nil {
			return err
		}
		if _, err = s.pool.ExecContext(ctx, "DELETE FROM public.retired_project_files WHERE project_id=$1", scope.Project); err != nil {
			return err
		}
	}
}
