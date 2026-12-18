package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/wingbywings/Aegiss/internal/memory"
)

type MemoryQuery struct {
	Text   string `json:"query"`
	Entity int64  `json:"entity,omitempty,string"`
}

type MemoryHit struct {
	Memory
	Exact    bool `json:"exact,omitempty"`
	Graph    bool `json:"graph,omitempty"`
	Semantic bool `json:"semantic,omitempty"`
}

func (s *AegissStore) LexicalMemory(ctx context.Context, project int64, q MemoryQuery) ([]MemoryHit, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	if q.Entity > 0 {
		if _, err := s.GetEntity(ctx, project, q.Entity); err != nil {
			return nil, err
		}
	}
	// Compute scores only after PostgreSQL has applied the visibility and project
	// filter. An anchor points to specific, authorized entity versions.
	rows, err := s.pool.QueryContext(ctx, `WITH visible AS MATERIALIZED (
		SELECT m.id AS memory_id,v.revision AS memory_revision,v.title AS name,v.body AS body_text,
			m.stable_key AS exact_key,v.conditions AS applicability,v.source_entity AS anchor,v.classification AS class
		`+memoryJoin+` WHERE m.project_id=$1 AND `+activeMemory+`),
		scored AS (SELECT memory_id,memory_revision,
			(lower(name)=lower($2) OR exact_key=lower($2) OR memory_id::text=$2) AS exact,
			coalesce($3>0 AND (anchor=$3 OR EXISTS(SELECT 1 FROM public.project_entity_links
				WHERE project_id=$1 AND ((anchor_id=$3 AND target_id=anchor) OR (target_id=$3 AND anchor_id=anchor)))),false) AS linked,
			CASE WHEN $2<>'' AND strpos(lower(name||' '||body_text),lower($2))>0 THEN 1.0 ELSE 0 END
			+ts_rank_cd(to_tsvector('english'::regconfig,name||' '||body_text),plainto_tsquery('english'::regconfig,nullif($2,'')))
			AS fts,
			(SELECT count(*) FROM unnest($4::text[]) AS term WHERE strpos(name||' '||body_text,term)>0) AS han
			FROM visible WHERE class<>'counterexample' OR ($2<>'' AND strpos(lower(applicability),lower($2))>0))
		SELECT `+memoryFields+`,exact,linked `+memoryJoin+`
		JOIN scored s ON (s.memory_id,s.memory_revision)=(m.id,v.revision)
		WHERE m.project_id=$1 AND (s.exact OR s.linked OR s.fts>0 OR s.han>0)
		ORDER BY s.exact DESC,s.linked DESC,s.fts DESC,s.han DESC,v.created_at DESC,m.id LIMIT 30`,
		project, strings.TrimSpace(q.Text), q.Entity, memory.HanTerms(q.Text))
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanMemoryHit)
}

func scanMemoryHit(row aegissScanner) (MemoryHit, error) {
	var x MemoryHit
	m := &x.Memory
	err := row.Scan(&m.ID, &m.Key, &m.Revision, &m.Locked, &m.Conflicted, &m.Current,
		&m.Title, &m.Text, &m.Class, &m.Conditions, &m.Entity, &m.ValidUntil, &m.Retired, &m.Source, &m.SourceRun, &m.SourceDigest, &m.CreatedAt,
		&x.Exact, &x.Graph)
	return x, err
}

type MemoryIndexConfig struct {
	Binding    string `json:"binding"`
	Dimensions int    `json:"dimensions"`
}

type MemorySettings struct {
	Curator    bool              `json:"curator_enabled"`
	Projection int64             `json:"projection_revision"`
	Projected  int64             `json:"projected_revision"`
	Active     MemoryIndexConfig `json:"active_index"`
}

func (s *AegissStore) MemorySettings(ctx context.Context, project int64) (MemorySettings, error) {
	var config MemorySettings
	err := s.pool.QueryRowContext(ctx, `SELECT coalesce(s.curator_enabled,false),coalesce(s.projection_revision,0),
		coalesce(s.projected_revision,0),coalesce(s.active_binding,''),coalesce(s.active_dimensions,0)
		FROM public.projects p LEFT JOIN public.memory_settings s ON p.id=s.project_id WHERE p.id=$1`, project).
		Scan(&config.Curator, &config.Projection, &config.Projected, &config.Active.Binding, &config.Active.Dimensions)
	return config, err
}

func (s *AegissStore) EnsureMemoryVector(ctx context.Context) error {
	_, err := s.pool.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS public.memory_embedding_chunks (
		project_id bigint NOT NULL, memory_id bigint NOT NULL, revision int NOT NULL, model_binding text NOT NULL,
		dimensions int NOT NULL, slice_version int NOT NULL CHECK(slice_version=1), ordinal int NOT NULL,
		embedding public.vector NOT NULL CHECK(public.vector_dims(embedding)=dimensions),
		PRIMARY KEY(project_id,model_binding,dimensions,slice_version,memory_id,revision,ordinal),
		FOREIGN KEY(project_id,memory_id,revision) REFERENCES public.memory_versions(project_id,memory_id,revision)
	)`)
	return err
}

func (s *AegissStore) PendingMemoryEmbeddings(ctx context.Context, project int64, config MemoryIndexConfig, limit int) ([]Memory, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+memoryFields+memoryJoin+` WHERE m.project_id=$1 AND `+activeMemory+`
		AND v.classification<>'counterexample'
		AND NOT EXISTS (SELECT 1 FROM public.memory_embedding_chunks c WHERE
			(c.project_id,c.memory_id,c.revision)=(v.project_id,v.memory_id,v.revision)
			AND c.model_binding=$2 AND c.dimensions=$3 AND c.slice_version=1)
		ORDER BY m.id LIMIT $4`, project, config.Binding, config.Dimensions, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanMemory)
}

func (s *AegissStore) SaveMemoryEmbeddings(ctx context.Context, project int64, m Memory, config MemoryIndexConfig, vectors [][]float32) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var revision int
	err = tx.QueryRowContext(ctx, `SELECT v.revision `+memoryJoin+` WHERE m.project_id=$1 AND m.id=$2 AND v.revision=$3 AND `+activeMemory+
		` FOR SHARE OF m`, project, m.ID, m.Revision).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for index, vec := range vectors {
		raw, err := json.Marshal(vec)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.memory_embedding_chunks
			(project_id,memory_id,revision,model_binding,dimensions,slice_version,ordinal,embedding)
			VALUES($1,$2,$3,$4,$5,1,$6,$7::text::public.vector) ON CONFLICT DO NOTHING`,
			project, m.ID, revision, config.Binding, config.Dimensions, index, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *AegissStore) SemanticMemory(ctx context.Context, project int64, config MemoryIndexConfig, embedding []float32) ([]MemoryHit, error) {
	if len(embedding) != config.Dimensions {
		return nil, memory.ErrInvalid
	}
	raw, err := json.Marshal(embedding)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `WITH eligible AS MATERIALIZED (
		SELECT c.memory_id,c.revision,c.embedding FROM public.memory_embedding_chunks c
		JOIN public.memories m ON (m.project_id,m.id)=(c.project_id,c.memory_id)
		JOIN public.memory_versions v ON (v.project_id,v.memory_id,v.revision)=(c.project_id,c.memory_id,c.revision)
		WHERE c.project_id=$1 AND c.model_binding=$2 AND c.dimensions=$3 AND c.slice_version=1
		AND v.classification<>'counterexample' AND `+activeMemory+`),
		scored AS (SELECT memory_id,revision,min(embedding OPERATOR(public.<=>) $4::text::public.vector) AS distance
			FROM eligible GROUP BY memory_id,revision)
		SELECT `+memoryFields+`,false,false `+memoryJoin+` JOIN scored s ON (s.memory_id,s.revision)=(m.id,v.revision)
		WHERE m.project_id=$1 AND distance<0.65 ORDER BY distance,m.id LIMIT 30`, project, config.Binding, config.Dimensions, string(raw))
	if err != nil {
		return nil, err
	}
	hits, err := collectMemoryRows(rows, scanMemoryHit)
	for i := range hits {
		hits[i].Semantic = true
	}
	return hits, err
}

func (s *AegissStore) ActivateMemoryIndex(ctx context.Context, project int64, config MemoryIndexConfig, current MemorySettings) error {
	result, err := s.pool.ExecContext(ctx, `UPDATE public.memory_settings s SET active_binding=$2,active_dimensions=$3
		WHERE s.project_id=$1 AND s.projection_revision=$4 AND coalesce(s.active_binding,'')=$5 AND coalesce(s.active_dimensions,0)=$6 AND NOT EXISTS (
			SELECT 1 `+memoryJoin+` WHERE m.project_id=$1 AND `+activeMemory+`
			AND v.classification<>'counterexample' AND NOT EXISTS(
				SELECT 1 FROM public.memory_embedding_chunks c WHERE
				(c.project_id,c.memory_id,c.revision)=(v.project_id,v.memory_id,v.revision)
				AND c.model_binding=$2 AND c.dimensions=$3 AND c.slice_version=1))`,
		project, config.Binding, config.Dimensions, current.Projection, current.Active.Binding, current.Active.Dimensions)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return ErrAegissStale
	}
	return err
}
