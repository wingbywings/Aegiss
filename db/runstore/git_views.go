package runstore

import (
	"context"
	"database/sql"
	"github.com/wingbywings/Aegiss/internal/artifactgit"
	"time"
)

type GitEvent struct {
	Seq       int64     `json:"seq"`
	Artifact  int64     `json:"artifact_id"`
	Operation string    `json:"op"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Version   int       `json:"version"`
	At        time.Time `json:"at"`
	OID       string    `json:"oid"`
	Excluded  string    `json:"excluded"`
	Withdrawn bool      `json:"withdrawn"`
	Tagged    bool      `json:"tagged"`
}

func (s *AegissStore) GitHistory(ctx context.Context, p, before int64, tree bool) (string, []GitEvent, error) {
	rows, err := s.pool.QueryContext(ctx, `WITH visible AS (
 SELECT h.*,a.withdrawn_at IS NOT NULL AS withdrawn, row_number() OVER(PARTITION BY a.name ORDER BY a.version DESC,h.seq DESC) AS rank
 FROM public.domain_artifact_history h JOIN public.domain_artifacts a ON a.project_id=h.project_id AND a.id=h.artifact_id
 WHERE h.project_id=$1 AND (NOT $3 OR a.withdrawn_at IS NULL)
 )
 SELECT seq,artifact_id,op,name,source_path,version,at,coalesce(commit_oid,''),coalesce(excluded,'pending'),withdrawn,tagged
 FROM visible WHERE (NOT $3 OR rank=1) AND ($2::bigint=0 OR seq<$2) ORDER BY seq DESC LIMIT 100`, p, before, tree)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	out := []GitEvent{}
	for rows.Next() {
		var e GitEvent
		if err = rows.Scan(&e.Seq, &e.Artifact, &e.Operation, &e.Name, &e.Path, &e.Version, &e.At, &e.OID, &e.Excluded, &e.Withdrawn, &e.Tagged); err != nil {
			return "", nil, err
		}
		if e.Excluded != "" {
			e.Name = ""
			e.Path = ""
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return "", nil, err
	}
	var head string
	err = s.pool.QueryRowContext(ctx, `SELECT coalesce((SELECT commit_oid FROM public.domain_artifact_history WHERE project_id=$1 AND commit_oid IS NOT NULL ORDER BY seq DESC LIMIT 1),'')`, p).Scan(&head)
	return head, out, err
}
func (s *AegissStore) TagArtifact(ctx context.Context, root string, p, seq int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = gitWriterLock(ctx, tx, p); err != nil {
		return err
	}
	var oid string
	err = tx.QueryRowContext(ctx, `UPDATE public.domain_artifact_history h SET tagged=true
 FROM public.domain_artifacts a
 WHERE h.project_id=$1 AND h.seq=$2 AND h.commit_oid IS NOT NULL AND h.excluded=''
   AND h.op<>'withdraw' AND a.project_id=h.project_id AND a.id=h.artifact_id AND a.withdrawn_at IS NULL
 RETURNING h.commit_oid`, p, seq).Scan(&oid)
	if err != nil {
		return err
	}
	if err = artifactgit.Tag(ctx, root, p, seq, oid); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *AegissStore) RebuildGitRefs(ctx context.Context, root string, p int64) error {
	if err := s.RebuildProposals(ctx, root, p); err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = gitWriterLock(ctx, tx, p); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,commit_oid FROM public.domain_artifact_history WHERE project_id=$1 AND tagged AND commit_oid IS NOT NULL ORDER BY seq`, p)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var oid string
		if err = rows.Scan(&seq, &oid); err != nil {
			return err
		}
		if err = artifactgit.Tag(ctx, root, p, seq, oid); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *AegissStore) gitText(ctx context.Context, project, id int64, name string) ([]byte, error) {
	var data []byte
	var size int
	var aName, aPath, aKind string
	var excluded sql.NullString
	err := s.pool.QueryRowContext(ctx, `SELECT octet_length(a.content),a.name,a.source_path,a.kind,h.excluded,
 CASE WHEN octet_length(a.content)<=524288 THEN a.content ELSE NULL::bytea END
 FROM public.domain_artifacts a
 JOIN public.domain_artifact_history h ON h.project_id=a.project_id AND h.artifact_id=a.id
 WHERE a.project_id=$1 AND a.withdrawn_at IS NULL AND (a.id=$2 OR ($2=0 AND a.name=$3)) AND `+ordinaryArtifactSQL+`
 ORDER BY a.version DESC,h.seq DESC LIMIT 1`, project, id, name).Scan(&size, &aName, &aPath, &aKind, &excluded, &data)
	if err == sql.ErrNoRows && id == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if excluded.Valid && excluded.String != "" {
		return nil, ErrArtifactKind
	}
	if size > 512<<10 {
		if !excluded.Valid && artifactgit.Exclusion(aName, aPath, aKind, nil) != "" {
			return nil, ErrArtifactKind
		}
		// Return a non-UTF8 placeholder so artifactgit.Diff reports a large/binary summary without loading full bytes.
		return []byte{0}, nil
	}
	if !excluded.Valid && artifactgit.Exclusion(aName, aPath, aKind, data) != "" {
		return nil, ErrArtifactKind
	}
	return data, nil
}
func (s *AegissStore) GitDiff(ctx context.Context, p, from, to, proposal int64) (string, error) {
	var left, right []byte
	var err error
	if proposal > 0 {
		item, data, e := s.GitProposalData(ctx, p, proposal)
		if e != nil {
			return "", e
		}
		left, err = s.gitText(ctx, p, 0, item.Name)
		right = data
	} else if from > 0 && to > 0 {
		left, err = s.gitText(ctx, p, from, "")
		if err == nil {
			right, err = s.gitText(ctx, p, to, "")
		}
	} else {
		return "", ErrArtifactKind
	}
	if err != nil {
		return "", err
	}
	return artifactgit.Diff(ctx, left, right)
}
