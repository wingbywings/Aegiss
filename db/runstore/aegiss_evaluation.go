package runstore

import "context"

// Extend only the current verifier lease, never a paused or reclaimed one.
func (s *AegissStore) ExtendReview(ctx context.Context, run ProjectRun) error {
	result, err := s.pool.ExecContext(ctx, `UPDATE public.runs SET plan_lease_until=clock_timestamp()+interval '200 seconds'
 WHERE project_id=$1 AND id=$2 AND generation=$3 AND revision=$4 AND state='evaluating' AND plan_lease_until>clock_timestamp()`, run.ProjectID, run.ID, run.Generation, run.Revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	return nil
}

func (s *AegissStore) ClaimRunEvaluation(ctx context.Context) (ProjectRun, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRun{}, err
	}
	defer tx.Rollback()
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `
		WITH next AS (
			SELECT id FROM public.runs r WHERE state = 'evaluating' AND NOT EXISTS(
				SELECT 1 FROM public.device_operations d WHERE (d.project_id,d.run_id)=(r.project_id,r.id) AND d.status IN ('executing','unknown'))
				AND (plan_lease_until IS NULL OR plan_lease_until <= clock_timestamp())
			ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1
		)
		UPDATE public.runs SET plan_lease_until = clock_timestamp() + interval '45 seconds',
			revision = revision + 1, last_seq = last_seq + 1
		WHERE id = (SELECT id FROM next) RETURNING `+runFields))
	if err != nil {
		return ProjectRun{}, err
	}
	if err := appendRunEvent(ctx, tx, run, "run.verifying", map[string]string{"state": run.State}); err != nil {
		return ProjectRun{}, err
	}
	return run, tx.Commit()
}
