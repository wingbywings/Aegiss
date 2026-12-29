package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"

	"github.com/wingbywings/Aegiss/internal/artifactgit"
)

type GitReport struct {
	Events   int64  `json:"events"`
	Excluded int64  `json:"excluded"`
	Pending  int64  `json:"pending"`
	Head     string `json:"head"`
}

var ErrArtifactProjection = errors.New("artifact git projection diverged")

// Aggregate without exposing raw contents or filenames. Preview rolls back even
// the temporary backfill, including on a pristine installation.
func (s *AegissStore) ArtifactGit(ctx context.Context, root string, project int64, mode string) (out GitReport, err error) {
	if root == "" || project < 1 {
		return out, ErrArtifactProjection
	}
	switch mode {
	case "apply", "dry-run", "verify", "sync":
	default:
		return out, ErrArtifactProjection
	}
	if mode != "sync" {
		tx, err := s.pool.BeginTx(ctx, nil)
		if err != nil {
			return out, err
		}
		defer tx.Rollback()
		if err = lockArtifactProject(ctx, tx, project); err != nil {
			return out, err
		}
		if mode == "dry-run" || mode == "verify" {
			if mode == "verify" {
				if err = gitWriterLock(ctx, tx, project); err != nil {
					return out, err
				}
			}
			rows, err := tx.QueryContext(ctx, gitEventsSQL+" ORDER BY h.seq", project)
			if err != nil {
				return out, err
			}
			defer rows.Close()
			for rows.Next() {
				e, oid, err := scanGitEvent(rows)
				if err != nil {
					return out, err
				}
				out.Events++
				if e.Excluded != "" {
					out.Excluded++
				}
				if oid == "" {
					out.Pending++
				}
				if mode == "verify" {
					if oid == "" || e.Seq != out.Events {
						return out, ErrArtifactProjection
					}
					if err = artifactgit.Verify(ctx, root, e, out.Head, oid); err != nil {
						return out, err
					}
				}
				out.Head = oid
			}
			if err = rows.Err(); err != nil {
				return out, err
			}
			if mode == "verify" {
				h, err := artifactgit.Head(ctx, root, project)
				if err != nil {
					return out, err
				}
				if h != out.Head {
					return out, ErrArtifactProjection
				}
			}
			return out, nil
		}
		if err = tx.Commit(); err != nil {
			return out, err
		}
	}
	// Snapshot a finite high-water mark. Each CAS is acknowledged separately, so
	// a crash leaves at most one unacknowledged ref update.
	var target int64
	if err = s.pool.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM public.domain_artifact_history WHERE project_id=$1", project).Scan(&target); err != nil {
		return out, err
	}
	var cursor int64
	for cursor < target {
		prev := cursor
		cursor, err = s.applyGitEvent(ctx, root, project)
		if err == nil && cursor <= prev {
			return out, ErrArtifactProjection
		}
		if err != nil {
			return out, err
		}
	}
	err = s.pool.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE excluded<>''),count(*) FILTER (WHERE commit_oid IS NULL),coalesce((SELECT commit_oid FROM public.domain_artifact_history WHERE project_id=$1 AND commit_oid IS NOT NULL ORDER BY seq DESC LIMIT 1),'') FROM public.domain_artifact_history WHERE project_id=$1`, project).Scan(&out.Events, &out.Excluded, &out.Pending, &out.Head)
	return out, err
}

const gitEventsSQL = `SELECT h.project_id,h.seq,h.artifact_id,h.name,h.source_path,h.kind,h.op,h.digest,h.version,h.at,a.content,coalesce(h.commit_oid,''),coalesce(h.excluded,'') FROM public.domain_artifact_history h JOIN public.domain_artifacts a ON a.project_id=h.project_id AND a.id=h.artifact_id WHERE h.project_id=$1`

func scanGitEvent(r interface{ Scan(...any) error }) (e artifactgit.Entry, oid string, err error) {
	err = r.Scan(&e.Project, &e.Seq, &e.Artifact, &e.Name, &e.Path, &e.Kind, &e.Operation, &e.Digest, &e.Version, &e.At, &e.Content, &oid, &e.Excluded)
	if err != nil {
		return
	}
	if fmt.Sprintf("%x", sha256.Sum256(e.Content)) != e.Digest {
		return e, "", ErrArtifactProjection
	}
	if e.Excluded == "" {
		e.Excluded = artifactgit.Exclusion(e.Name, e.Path, e.Kind, e.Content)
	}
	if e.Excluded != "" {
		e.Content = nil
	}
	return
}
func gitWriterLock(ctx context.Context, tx *sql.Tx, project int64) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('artifact-git:'||$1::bigint::text,0))`, project)
	return err
}
func (s *AegissStore) applyGitEvent(ctx context.Context, root string, project int64) (int64, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err = gitWriterLock(ctx, tx, project); err != nil {
		return 0, err
	}
	parent, err := artifactgit.Head(ctx, root, project)
	if err != nil {
		return 0, err
	}
	var seq int64
	if parent != "" {
		err = tx.QueryRowContext(ctx, `SELECT seq FROM public.domain_artifact_history WHERE project_id=$1 AND commit_oid=$2`, project, parent).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			// Only a deterministic replay of the next expected event may adopt an
			// unacknowledged head. Apply rejects all other ref values.
			err = tx.QueryRowContext(ctx, `SELECT seq,commit_oid FROM public.domain_artifact_history WHERE project_id=$1 AND commit_oid IS NOT NULL ORDER BY seq DESC LIMIT 1`, project).Scan(&seq, &parent)
			if errors.Is(err, sql.ErrNoRows) {
				seq = 0
				parent = ""
				err = nil
			}
		}
		if err != nil {
			return 0, err
		}
	}
	e, known, err := scanGitEvent(tx.QueryRowContext(ctx, gitEventsSQL+" AND h.seq=$2", project, seq+1))
	if errors.Is(err, sql.ErrNoRows) {
		h, readErr := artifactgit.Head(ctx, root, project)
		if readErr != nil || h != parent {
			return 0, ErrArtifactProjection
		}
		return seq, nil
	}
	if err != nil {
		return 0, err
	}
	oid, err := artifactgit.ApplyExpected(ctx, root, e, parent, known)
	if err != nil {
		return 0, err
	}
	if known != "" && oid != known {
		return 0, ErrArtifactProjection
	}
	if known == "" {
		if _, err = tx.ExecContext(ctx, `UPDATE public.domain_artifact_history SET commit_oid=$3,excluded=$4 WHERE project_id=$1 AND seq=$2`, project, e.Seq, oid, e.Excluded); err != nil {
			return 0, err
		}
	}
	return e.Seq, tx.Commit()
}

func (s *AegissStore) PendingGitProjects(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT DISTINCT project_id FROM public.domain_artifact_history WHERE commit_oid IS NULL ORDER BY project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
