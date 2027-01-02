package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"

	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/skills"
)

// Install one copy per instance and preserve its review across restarts.
func seedBuiltinSkills(ctx context.Context, q *sql.Conn, fresh bool) error {
	entries, err := skills.Catalog()
	if err != nil {
		return err
	}
	tx, err := q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range entries {
		if err := installBuiltin(ctx, tx, entry, fresh); err != nil {
			return err
		}
	}
	if err := removeRetiredBuiltinSkill(ctx, tx, "bitget-wallet"); err != nil {
		return err
	}
	return tx.Commit()
}

func removeRetiredBuiltinSkill(ctx context.Context, q *sql.Tx, name string) error {
	rows, err := q.QueryContext(ctx, `SELECT id FROM public.skill_candidates
 WHERE upload_id IS NULL AND archive IS NULL AND manifest->>'name'=$1`, name)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	if _, err := q.ExecContext(ctx, `UPDATE public.skill_candidates SET merged_into=NULL WHERE merged_into=ANY($1::bigint[])`, ids); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM public.skill_agent_bindings WHERE skill_id=ANY($1::bigint[])`, ids); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM public.skill_reviews WHERE skill_id=ANY($1::bigint[])`, ids); err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `DELETE FROM public.skill_candidates WHERE id=ANY($1::bigint[])`, ids)
	return err
}

func installBuiltin(ctx context.Context, q *sql.Tx, pkg skills.Builtin, fresh bool) error {
	manifest, err := json.Marshal(pkg.Manifest)
	if err != nil {
		return err
	}
	defaultState := pkg.DefaultState
	if defaultState == "" {
		defaultState = "enabled"
	}
	_, err = q.ExecContext(ctx, `WITH upgraded AS (
 UPDATE public.skill_candidates c SET archive_sha256=$1,manifest=$2::jsonb,review_revision=review_revision+1
 WHERE c.upload_id IS NULL AND c.archive IS NULL AND c.merged_into IS NULL AND c.manifest->>'name'=$3
 AND c.manifest->>'version' = ANY($4::text[]) AND c.review_state IN ('enabled','revoked','rejected')
 AND NOT EXISTS(SELECT FROM public.skill_candidates WHERE merged_into IS NULL AND archive_sha256=$1)
 RETURNING id,review_revision,archive_sha256,review_state
 ), installed AS (
		INSERT INTO public.skill_candidates(archive_sha256,manifest,review_state)
		SELECT $1,$2::jsonb,$5 WHERE NOT EXISTS (
			SELECT 1 FROM public.skill_candidates WHERE merged_into IS NULL AND manifest->>'name'=$3
			AND ((upload_id IS NULL AND archive IS NULL) OR review_state='enabled'))
		ON CONFLICT DO NOTHING RETURNING id,review_revision,archive_sha256,review_state
	)
	INSERT INTO public.skill_reviews(skill_id,review_revision,archive_sha256,decision)
	SELECT id,review_revision,archive_sha256,review_state FROM installed UNION ALL SELECT * FROM upgraded`, pkg.SHA256, manifest, pkg.Manifest.Name, pkg.UpgradeFrom, defaultState)
	if err != nil || !fresh {
		return err
	}
	if defaultState != "enabled" {
		return nil
	}
	for _, role := range pkg.DefaultRoles {
		_, err = q.ExecContext(ctx, `INSERT INTO public.skill_agent_bindings(skill_id,agent_key)
         SELECT id,$2 FROM public.skill_candidates WHERE archive_sha256=$1 AND merged_into IS NULL
         AND upload_id IS NULL AND archive IS NULL AND review_state='enabled' ON CONFLICT DO NOTHING`, pkg.SHA256, role)
		if err != nil {
			return err
		}
	}
	return nil
}

// Only a built-in row pinned to this exact archive can resolve embedded content.
func (c SkillCandidate) BuiltinPackage() (skills.Package, bool) {
	pkg, ok := skills.Lookup(c.Manifest.Name)
	if !c.Builtin || !ok || c.SHA256 != pkg.SHA256 || !manifestsEqual(c.Manifest, pkg.Manifest) {
		return skills.Package{}, false
	}
	return pkg, true
}

// manifestsEqual compares manifests while treating nil and empty slices as equal,
// avoiding spurious version_mismatch after PostgreSQL JSONB omitempty round-trips.
func manifestsEqual(a, b resource.SkillManifest) bool {
	if len(a.Requires) == 0 && len(b.Requires) == 0 {
		a.Requires = nil
		b.Requires = nil
	}
	if len(a.Permissions) == 0 && len(b.Permissions) == 0 {
		a.Permissions = nil
		b.Permissions = nil
	}
	return reflect.DeepEqual(a, b)
}
