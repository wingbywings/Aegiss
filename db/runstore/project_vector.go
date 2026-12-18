package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrVectorUnavailable = errors.New("pgvector is not installed in the public schema")

func (s *AegissStore) EnsureProjectVector(ctx context.Context) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(1198750678, 1)`); err != nil {
		return err
	}
	var supported bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_extension e
		JOIN pg_catalog.pg_namespace n ON n.oid=e.extnamespace WHERE e.extname='vector' AND n.nspname='public')`).Scan(&supported); err != nil {
		return err
	}
	if !supported {
		return ErrVectorUnavailable
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS public.project_index_documents (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		project_id bigint NOT NULL,
		upload_id bigint NOT NULL,
		model_binding text NOT NULL CHECK (model_binding ~ '^[0-9a-f]{64}$'),
		body text NOT NULL CHECK (octet_length(body)<=16384),
		embedding public.vector NOT NULL,
		UNIQUE(project_id,model_binding,upload_id),
		FOREIGN KEY(project_id,upload_id) REFERENCES public.uploads(project_id,id)
	)`); err != nil {
		return err
	}
	return tx.Commit()
}

type IndexedProjectText struct {
	ID     int64    `json:"id,string"`
	Upload int64    `json:"input_version,string"`
	Text   string   `json:"text"`
	Score  *float64 `json:"score,omitempty"`
}

func scanIndexDocument(row aegissScanner) (IndexedProjectText, error) {
	var item IndexedProjectText
	err := row.Scan(&item.ID, &item.Upload, &item.Text)
	return item, err
}

func (s *AegissStore) GetIndexDocument(ctx context.Context, project, upload int64, binding string) (IndexedProjectText, error) {
	return scanIndexDocument(s.pool.QueryRowContext(ctx, `SELECT id,upload_id,body FROM public.project_index_documents
		WHERE project_id=$1 AND upload_id=$2 AND model_binding=$3`, project, upload, binding))
}

func (s *AegissStore) SaveIndexDocument(ctx context.Context, project, upload int64, binding, text string, embedding []float32) (IndexedProjectText, error) {
	raw, err := json.Marshal(embedding)
	if err != nil {
		return IndexedProjectText{}, err
	}
	item, err := scanIndexDocument(s.pool.QueryRowContext(ctx, `INSERT INTO public.project_index_documents
		(project_id,upload_id,model_binding,body,embedding)
		VALUES ($1,$2,$3,$4,$5::text::public.vector)
		ON CONFLICT (project_id,model_binding,upload_id) DO NOTHING RETURNING id,upload_id,body`,
		project, upload, binding, text, string(raw)))
	if errors.Is(err, sql.ErrNoRows) {
		return s.GetIndexDocument(ctx, project, upload, binding)
	}
	return item, err
}

func (s *AegissStore) SearchIndexDocuments(ctx context.Context, project int64, binding string, embedding []float32) ([]IndexedProjectText, error) {
	raw, err := json.Marshal(embedding)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,upload_id,body,
		1-(embedding OPERATOR(public.<=>) $3::text::public.vector) AS score
		FROM public.project_index_documents WHERE project_id=$1 AND model_binding=$2
		ORDER BY score DESC,id LIMIT 20`, project, binding, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []IndexedProjectText{}
	for rows.Next() {
		var item IndexedProjectText
		if err := rows.Scan(&item.ID, &item.Upload, &item.Text, &item.Score); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
