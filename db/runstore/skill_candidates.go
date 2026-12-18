package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type SkillCandidate struct {
	ID             int64                  `json:"id,string"`
	UploadID       int64                  `json:"-"`
	Builtin        bool                   `json:"builtin,omitempty"`
	SHA256         string                 `json:"sha256"`
	Manifest       resource.SkillManifest `json:"manifest"`
	CreatedAt      time.Time              `json:"created_at"`
	ReviewState    string                 `json:"review_state"`
	ReviewRevision int64                  `json:"review_revision"`
}

const skillFields = "id,COALESCE(upload_id,0),upload_id IS NULL AND archive IS NULL,archive_sha256,manifest,created_at,review_state,review_revision"

func scanSkillCandidate(row aegissScanner) (SkillCandidate, error) {
	var result SkillCandidate
	var raw []byte
	err := row.Scan(&result.ID, &result.UploadID, &result.Builtin, &result.SHA256, &raw, &result.CreatedAt, &result.ReviewState, &result.ReviewRevision)
	if err != nil {
		return result, err
	}
	return result, json.Unmarshal(raw, &result.Manifest)
}

func (s *AegissStore) ReviewSkillCandidate(ctx context.Context, id, revision int64, digest, state string) (SkillCandidate, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return SkillCandidate{}, err
	}
	defer tx.Rollback()
	item, err := scanSkillCandidate(tx.QueryRowContext(ctx, `SELECT `+skillFields+`
		FROM public.skill_candidates WHERE merged_into IS NULL AND id=$1 FOR UPDATE`, id))
	if err != nil {
		return item, err
	}
	if item.SHA256 != digest || item.ReviewRevision != revision {
		return item, ErrAegissStale
	}
	item, err = reviewSkill(ctx, tx, item, state)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

func reviewSkill(ctx context.Context, tx *sql.Tx, item SkillCandidate, state string) (SkillCandidate, error) {
	if state == item.ReviewState {
		return item, nil
	}
	switch state {
	case "enabled":
		var occupied bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.skill_candidates
			WHERE merged_into IS NULL AND review_state='enabled' AND manifest->>'name'=$1)`, item.Manifest.Name).Scan(&occupied); err != nil {
			return item, err
		}
		if occupied {
			return item, ErrAegissConflict
		}
	case "rejected":
		if item.ReviewState == "enabled" {
			return item, ErrAegissConflict
		}
	case "revoked":
		if item.ReviewState != "enabled" {
			return item, ErrAegissConflict
		}
	default:
		return item, ErrAegissConflict
	}
	item, err := scanSkillCandidate(tx.QueryRowContext(ctx, `UPDATE public.skill_candidates
		SET review_state=$2,review_revision=review_revision+1 WHERE id=$1 RETURNING `+skillFields,
		item.ID, state))
	if err != nil {
		return item, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.skill_reviews(skill_id,review_revision,archive_sha256,decision)
		VALUES ($1,$2,$3,$4)`, item.ID, item.ReviewRevision, item.SHA256, item.ReviewState)
	return item, err
}

func (s *AegissStore) GetProjectUpload(ctx context.Context, project, id int64) (ProjectUpload, string, error) {
	var result ProjectUpload
	var path string
	err := s.pool.QueryRowContext(ctx, `SELECT id,sha256,size_bytes,path,display_name FROM public.uploads
		WHERE project_id=$1 AND id=$2`, project, id).Scan(&result.ID, &result.SHA256, &result.Size, &path, &result.Name)
	return result, path, err
}

// RegisterSkillCandidate stores an immutable package. Editing an enabled skill
// moves its grants only when its same-name replacement is enabled atomically.
func (s *AegissStore) RegisterSkillCandidate(ctx context.Context, key string, archive []byte, m resource.SkillManifest, previous *SkillCandidate, enable bool) (SkillCandidate, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return SkillCandidate{}, err
	}
	defer tx.Rollback()
	digest := sha256.Sum256(archive)
	request := aegissRequest{action: "import-skill", key: key, hash: digest}
	if key != "" {
		id, err := request.reserve(ctx, tx)
		if err != nil {
			return SkillCandidate{}, err
		}
		if id != 0 {
			return scanSkillCandidate(tx.QueryRowContext(ctx, `SELECT `+skillFields+` FROM public.skill_candidates WHERE id=$1`, id))
		}
	}
	body, err := json.Marshal(m)
	if err != nil {
		return SkillCandidate{}, err
	}
	sha := hex.EncodeToString(digest[:])
	item, err := scanSkillCandidate(tx.QueryRowContext(ctx, `INSERT INTO public.skill_candidates(archive_sha256,manifest,archive)
		VALUES ($1,$2,$3) ON CONFLICT (archive_sha256) WHERE merged_into IS NULL DO NOTHING RETURNING `+skillFields, sha, body, archive))
	if errors.Is(err, sql.ErrNoRows) {
		item, err = scanSkillCandidate(tx.QueryRowContext(ctx, `SELECT `+skillFields+`
			FROM public.skill_candidates WHERE merged_into IS NULL AND archive_sha256=$1 FOR UPDATE`, sha))
	}
	if err != nil {
		return item, err
	}
	// Recheck even a disabled source version. It may have been removed
	// after the editor loaded it but before this transaction started.
	if previous != nil {
		old, err := scanSkillCandidate(tx.QueryRowContext(ctx, `SELECT `+skillFields+` FROM public.skill_candidates WHERE id=$1 AND merged_into IS NULL FOR UPDATE`, previous.ID))
		if err != nil {
			return item, err
		}
		if old.ReviewRevision != previous.ReviewRevision {
			return item, ErrAegissStale
		}
		previous = &old
	}
	if enable && previous != nil && previous.ReviewState == "enabled" && previous.ID != item.ID {
		if previous.Manifest.Name != item.Manifest.Name || item.Builtin {
			return item, ErrAegissConflict
		}
		if _, err = reviewSkill(ctx, tx, *previous, "revoked"); err != nil {
			return item, err
		}
		if _, err = tx.ExecContext(ctx, `WITH moved AS (
 DELETE FROM public.skill_agent_bindings WHERE skill_id=$1 RETURNING project_id,agent_key
 ), roles AS (
 UPDATE public.global_role_models r SET skill_revision=skill_revision+1 FROM moved m
 WHERE m.project_id IS NULL AND r.role_key=CASE m.agent_key WHEN 'mainagent' THEN 'main' ELSE m.agent_key END
 ), templates AS (
 UPDATE public.chat_agents a SET skill_revision=skill_revision+1 FROM moved m
 WHERE a.project_id=m.project_id AND a.agent_key=m.agent_key
 )
 INSERT INTO public.skill_agent_bindings(project_id,agent_key,skill_id)
 SELECT project_id,agent_key,$2 FROM moved ON CONFLICT DO NOTHING`, previous.ID, item.ID); err != nil {
			return item, err
		}
	}
	if enable {
		item, err = reviewSkill(ctx, tx, item, "enabled")
		if err != nil {
			return item, err
		}
	}
	if key != "" {
		if err := request.complete(ctx, tx, item.ID); err != nil {
			return item, err
		}
	}
	return item, tx.Commit()
}

// Existing ZIP imports refer to immutable uploads. Resolve their source here,
// never by the domain of the calling agent.
func (s *AegissStore) SkillArchive(ctx context.Context, item SkillCandidate) (archive []byte, source int64, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT c.archive,coalesce(u.project_id,0)
	FROM public.skill_candidates c LEFT JOIN public.uploads u ON u.id=c.upload_id
	WHERE c.id=$1 AND c.archive_sha256=$2 AND c.merged_into IS NULL AND (c.archive IS NULL OR sha256(c.archive)=decode(c.archive_sha256,'hex'))`, item.ID, item.SHA256).Scan(&archive, &source)
	return
}

func (s *AegissStore) GetSkillCandidate(ctx context.Context, id int64) (SkillCandidate, error) {
	return scanSkillCandidate(s.pool.QueryRowContext(ctx, `SELECT `+skillFields+`
		FROM public.skill_candidates WHERE merged_into IS NULL AND id=$1`, id))
}

func (s *AegissStore) ListSkillCandidates(ctx context.Context, after int64, limit int) ([]SkillCandidate, error) {
	return s.querySkills(ctx, `merged_into IS NULL AND id>$1 ORDER BY id LIMIT $2`, after, limit)
}

func (s *AegissStore) querySkills(ctx context.Context, where string, args ...any) ([]SkillCandidate, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+skillFields+` FROM public.skill_candidates WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SkillCandidate{}
	for rows.Next() {
		item, err := scanSkillCandidate(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// Replay and fork may skip planning entirely. Recheck access before restoring
// the frozen plan, including when the fork inherits all its outputs.
func checkRestoredSkill(ctx context.Context, tx *sql.Tx, def taskplan.Definition) error {
	ref := def.Skill
	if ref == nil {
		return nil
	}
	// Every executor slot uses the global Worker grant.
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.skill_candidates c
        JOIN public.skill_agent_bindings b ON b.skill_id=c.id AND b.agent_key='worker' AND b.project_id IS NULL
        WHERE c.merged_into IS NULL AND c.id::text=$1 AND c.archive_sha256=$2 AND c.review_revision=$3
        AND c.review_state='enabled')`, ref.ID, ref.Digest, ref.Revision).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrAegissConflict
	}
	return nil
}
