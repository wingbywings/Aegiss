package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
)

type ProjectEntity struct {
	ID       int64           `json:"id,string"`
	EntityID int64           `json:"entity_id,string"`
	Kind     string          `json:"kind"`
	Source   string          `json:"source"`
	Version  string          `json:"version"`
	Evidence json.RawMessage `json:"evidence"`
}

type EntityLink struct {
	Relation string `json:"relation"`
	ProjectEntity
}

const entityFields = "v.id,e.id,e.kind,e.source_key,v.version_key,v.evidence"
const entityJoin = ` FROM public.project_entity_versions v JOIN public.project_entities e
	ON (e.project_id,e.id)=(v.project_id,v.entity_id) `

func scanEntity(row aegissScanner) (ProjectEntity, error) {
	var item ProjectEntity
	err := row.Scan(&item.ID, &item.EntityID, &item.Kind, &item.Source, &item.Version, &item.Evidence)
	return item, err
}

func saveEntity(ctx context.Context, tx *sql.Tx, project int64, item ProjectEntity) (ProjectEntity, error) {
	err := tx.QueryRowContext(ctx, `INSERT INTO public.project_entities(project_id,kind,source_key) VALUES ($1,$2,$3)
		ON CONFLICT (project_id,kind,source_key) DO UPDATE SET source_key=EXCLUDED.source_key RETURNING id`,
		project, item.Kind, item.Source).Scan(&item.EntityID)
	if err != nil {
		return item, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.project_entity_versions(project_id,entity_id,version_key,evidence)
		VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, project, item.EntityID, item.Version, item.Evidence)
	if err != nil {
		return item, err
	}
	item, err = scanEntity(tx.QueryRowContext(ctx, `SELECT `+entityFields+entityJoin+
		`WHERE v.project_id=$1 AND v.entity_id=$2 AND v.version_key=$3`, project, item.EntityID, item.Version))
	if err == nil && item.Kind == "memory_note" {
		err = rememberLegacyNote(ctx, tx, project, item)
	}
	return item, err
}

func (s *AegissStore) SaveEntityGraph(ctx context.Context, project int64, anchor ProjectEntity, links []EntityLink) (ProjectEntity, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return ProjectEntity{}, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, project).Scan(&project); err != nil {
		return ProjectEntity{}, err
	}
	anchor, err = saveEntity(ctx, tx, project, anchor)
	if err != nil {
		return ProjectEntity{}, err
	}
	for _, l := range links {
		target, err := saveEntity(ctx, tx, project, l.ProjectEntity)
		if err != nil {
			return ProjectEntity{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO public.project_entity_links(project_id,anchor_id,target_id,relation)
			VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, project, anchor.ID, target.ID, l.Relation); err != nil {
			return ProjectEntity{}, err
		}
	}
	return anchor, tx.Commit()
}

func (s *AegissStore) GetEntity(ctx context.Context, project, id int64) (ProjectEntity, error) {
	return scanEntity(s.pool.QueryRowContext(ctx, `SELECT `+entityFields+entityJoin+
		`WHERE v.project_id=$1 AND v.id=$2`, project, id))
}

func (s *AegissStore) ListEntities(ctx context.Context, project, after int64, kind string, limit int) ([]ProjectEntity, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+entityFields+entityJoin+
		`WHERE v.project_id=$1 AND v.id>$2 AND ($3='' OR e.kind=$3) ORDER BY v.id LIMIT $4`, project, after, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProjectEntity{}
	for rows.Next() {
		item, err := scanEntity(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) ListEntityLinks(ctx context.Context, project, anchor int64) ([]EntityLink, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT l.relation,`+entityFields+entityJoin+
		`JOIN public.project_entity_links l ON (l.project_id,l.target_id)=(v.project_id,v.id)
		WHERE l.project_id=$1 AND l.anchor_id=$2 ORDER BY l.relation,v.id`, project, anchor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []EntityLink{}
	for rows.Next() {
		var l EntityLink
		if err := rows.Scan(&l.Relation, &l.ID, &l.EntityID, &l.Kind, &l.Source, &l.Version, &l.Evidence); err != nil {
			return nil, err
		}
		items = append(items, l)
	}
	return items, rows.Err()
}

func (s *AegissStore) ListUploads(ctx context.Context, project, after int64, limit int) ([]ProjectUpload, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,sha256,size_bytes,display_name FROM public.uploads
		WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProjectUpload{}
	for rows.Next() {
		var item ProjectUpload
		if err := rows.Scan(&item.ID, &item.SHA256, &item.Size, &item.Name); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type EntityNeighbor struct {
	ProjectEntity
	From []string `json:"from"`
	To   []string `json:"to"`
}

func (s *AegissStore) EntityNeighbors(ctx context.Context, project, id, after int64, relation string, limit int) ([]EntityNeighbor, error) {
	if _, err := s.GetEntity(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+entityFields+`,
		to_json(ARRAY(SELECT l.relation FROM public.project_entity_links l WHERE l.project_id=$1
			AND l.anchor_id=v.id AND l.target_id=$2 AND ($4='' OR l.relation=$4) ORDER BY l.relation)),
		to_json(ARRAY(SELECT l.relation FROM public.project_entity_links l WHERE l.project_id=$1
			AND l.anchor_id=$2 AND l.target_id=v.id AND ($4='' OR l.relation=$4) ORDER BY l.relation))`+entityJoin+`
		WHERE v.project_id=$1 AND v.id>$3 AND v.id IN (
			SELECT anchor_id FROM public.project_entity_links WHERE project_id=$1 AND target_id=$2 AND ($4='' OR relation=$4)
			UNION SELECT target_id FROM public.project_entity_links WHERE project_id=$1 AND anchor_id=$2 AND ($4='' OR relation=$4)
		) ORDER BY v.id LIMIT $5`, project, id, after, relation, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []EntityNeighbor{}
	for rows.Next() {
		var item EntityNeighbor
		var from, to []byte
		if err := rows.Scan(&item.ID, &item.EntityID, &item.Kind, &item.Source, &item.Version, &item.Evidence, &from, &to); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(from, &item.From); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(to, &item.To); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) ListRunInputVersions(ctx context.Context, project, run int64) ([]ProjectUpload, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT i.upload_id,i.snapshot->>'sha256',(i.snapshot->>'size_bytes')::bigint,u.display_name
		FROM public.run_inputs i JOIN public.uploads u ON (u.project_id,u.id)=(i.project_id,i.upload_id)
		WHERE i.project_id=$1 AND i.run_id=$2 ORDER BY i.upload_id`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProjectUpload{}
	for rows.Next() {
		var item ProjectUpload
		if err := rows.Scan(&item.ID, &item.SHA256, &item.Size, &item.Name); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
