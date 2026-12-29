package runstore

import (
	"context"
	"database/sql"
)

// lockArtifactProject serializes both version and event sequence allocation.
// Backfill before changing a legacy artifact so its old metadata is preserved.
func lockArtifactProject(ctx context.Context, tx *sql.Tx, project int64) error {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, project).Scan(&id); err != nil {
		return err
	}
	return backfillArtifactHistory(ctx, tx, project)
}

// backfillArtifactHistory requires the caller to hold the project row lock.
// Historical rows only contain the last known metadata. Emit the publication
// and, where applicable, withdrawal in stable artifact order.
func backfillArtifactHistory(ctx context.Context, tx *sql.Tx, project int64) error {
	_, err := tx.ExecContext(ctx, `
WITH missing AS (
    SELECT a.id,a.name,a.source_path,a.kind,a.digest,a.version,a.created_at,a.withdrawn_at
    FROM public.domain_artifacts a
    WHERE a.project_id=$1 AND NOT EXISTS (
        SELECT 1 FROM public.domain_artifact_history h
        WHERE h.project_id=$1 AND h.artifact_id=a.id AND h.op='publish'
    )
), head AS (
    SELECT coalesce(max(seq),0) AS last_seq FROM public.domain_artifact_history WHERE project_id=$1
)
INSERT INTO public.domain_artifact_history(project_id,seq,artifact_id,op,name,source_path,kind,digest,version,at)
SELECT $1,head.last_seq+row_number() OVER (ORDER BY a.id,e.ordinal),a.id,e.op,
       a.name,a.source_path,a.kind,a.digest,a.version,e.at
FROM missing a CROSS JOIN head
CROSS JOIN LATERAL (VALUES (1,'publish',a.created_at),(2,'withdraw',a.withdrawn_at)) AS e(ordinal,op,at)
WHERE e.at IS NOT NULL`, project)
	return err
}

func appendArtifactHistory(ctx context.Context, tx *sql.Tx, project int64, op string, a DomainArtifact) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO public.domain_artifact_history(project_id,seq,artifact_id,op,name,source_path,kind,digest,version,at)
SELECT $1,coalesce(max(seq),0)+1,$2,$3,$4,$5,$6,$7,$8,
       CASE $3 WHEN 'publish' THEN $9::timestamptz WHEN 'withdraw' THEN $10::timestamptz ELSE clock_timestamp() END
FROM public.domain_artifact_history WHERE project_id=$1`,
		project, a.ID, op, a.Name, a.Path, a.Kind, a.Digest, a.Version, a.Created, a.Withdrawn)
	return err
}

// withdrawArtifacts uses the affected rows as event snapshots. Already withdrawn
// artifacts are idempotent, but an unknown single artifact still returns ErrNoRows.
func (s *AegissStore) withdrawArtifacts(ctx context.Context, project int64, id *int64, path string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockArtifactProject(ctx, tx, project); err != nil {
		return err
	}
	var count int64
	err = tx.QueryRowContext(ctx, `
WITH changed AS (
    UPDATE public.domain_artifacts SET withdrawn_at=clock_timestamp()
    WHERE project_id=$1 AND withdrawn_at IS NULL
      AND CASE WHEN $2::bigint IS NULL THEN source_path=$3 ELSE id=$2 END
    RETURNING id,name,source_path,kind,digest,version,withdrawn_at
), head AS (
    SELECT coalesce(max(seq),0) AS last_seq FROM public.domain_artifact_history WHERE project_id=$1
), events AS (
    INSERT INTO public.domain_artifact_history(project_id,seq,artifact_id,op,name,source_path,kind,digest,version,at)
    SELECT $1,head.last_seq+row_number() OVER (ORDER BY a.id),a.id,'withdraw',
           a.name,a.source_path,a.kind,a.digest,a.version,a.withdrawn_at
    FROM changed a CROSS JOIN head
    RETURNING seq
)
SELECT count(*) FROM events`, project, id, path).Scan(&count)
	if err != nil {
		return err
	}
	if id != nil && count == 0 {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.domain_artifacts WHERE project_id=$1 AND id=$2)`, project, *id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
	}
	return tx.Commit()
}
