package runstore

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"
)

// KnowledgeIndex is bound to one domain and one embedding space. Embed must
// redact the input before sending it to the configured service.
type KnowledgeIndex struct {
	ProjectID      int64
	Binding, Model string
	Dimensions     int
	Embed          func(context.Context, string) ([]float32, error)
	retryAt        atomic.Int64
}

// Back off briefly on provider failure. Cancellation by a caller (e.g. a
// superseded UI search) should not affect other callers.
func (idx *KnowledgeIndex) BackingOff() bool {
	return time.Now().Unix() < idx.retryAt.Load()
}

func (idx *KnowledgeIndex) embed(ctx context.Context, timeout time.Duration, text string) ([]float32, error) {
	call, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	vec, err := idx.Embed(call, text)
	if err == nil && len(vec) != idx.Dimensions {
		err = ErrVectorUnavailable
	}
	if err != nil && ctx.Err() == nil {
		idx.retryAt.Store(time.Now().Add(20 * time.Second).Unix())
	}
	return vec, err
}

func (s *AegissStore) EnsureKnowledgeVector(ctx context.Context) error {
	_, err := s.pool.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS public.knowledge_embeddings (
 project_id bigint NOT NULL, version_id bigint NOT NULL, binding text NOT NULL,
 dimensions int NOT NULL, embedding public.vector NOT NULL CHECK(public.vector_dims(embedding)=dimensions),
 PRIMARY KEY(project_id,binding,dimensions,version_id),
 FOREIGN KEY(project_id,version_id) REFERENCES public.knowledge_versions(project_id,id) ON DELETE CASCADE
 )`)
	return err
}

const knowledgeIndexed = ` FROM public.knowledge_live k
 LEFT JOIN public.knowledge_embeddings e ON e.project_id=k.project_id AND e.version_id=k.id
 AND e.binding=$2 AND e.dimensions=$3
 WHERE k.project_id=$1 AND k.status='active'`

func (s *AegissStore) KnowledgeCoverage(ctx context.Context, idx *KnowledgeIndex) (indexed, total int, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT count(e.version_id),count(*)`+knowledgeIndexed, idx.ProjectID, idx.Binding, idx.Dimensions).Scan(&indexed, &total)
	return
}

// Discover new domains and newly enabled memories without restarting.
// Only IDs leave this query. Content is read under the domain's own index.
func (s *AegissStore) PendingKnowledgeProjects(ctx context.Context, scope int64, binding string, dimensions int) ([]int64, error) {
	return s.embeddingProjects(ctx, `SELECT DISTINCT k.project_id FROM public.knowledge_live k
 LEFT JOIN public.knowledge_settings d ON d.project_id=k.project_id
 WHERE ($1::bigint=0 OR k.project_id=$1) AND coalesce(d.recall,true) AND k.status='active'
 AND NOT EXISTS (SELECT 1 FROM public.knowledge_embeddings e
 WHERE e.project_id=k.project_id AND e.version_id=k.id AND e.binding=$2 AND e.dimensions=$3)
 ORDER BY k.project_id`, scope, binding, dimensions)
}

func (s *AegissStore) MemoryEmbeddingProjects(ctx context.Context) ([]int64, error) {
	return s.embeddingProjects(ctx, `SELECT DISTINCT project_id FROM public.memories ORDER BY project_id`)
}

func (s *AegissStore) embeddingProjects(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := s.pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// IndexKnowledge walks missing, immutable versions in small batches. The
// cursor advances past failed inputs and wraps to retry them on the next pass.
func (s *AegissStore) IndexKnowledge(ctx context.Context, idx *KnowledgeIndex, after int64) (int64, error) {
	if idx.BackingOff() {
		return after, nil
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT k.id`+knowledgeIndexed+`
 AND e.version_id IS NULL AND k.id>$4
 AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 ORDER BY k.id LIMIT 8`, idx.ProjectID, idx.Binding, idx.Dimensions, after)
	if err != nil {
		return after, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return after, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return after, err
	}
	for _, id := range ids {
		var input string
		err = s.pool.QueryRowContext(ctx, `SELECT coalesce((SELECT concat_ws(' ',k.subject,array_to_string(v.aliases,' '),k.predicate,k.object,array_to_string(v.object_aliases,' '),k.body)
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 WHERE k.project_id=$1 AND k.id=$2 AND k.status='active'
 AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)), '')`, idx.ProjectID, id).Scan(&input)
		if err != nil {
			return after, err
		}
		if input == "" {
			continue
		}
		vector, err := idx.embed(ctx, 10*time.Second, input)
		if err != nil {
			return id, err
		}
		raw, err := json.Marshal(vector)
		if err != nil {
			return id, err
		}
		_, err = s.pool.ExecContext(ctx, `INSERT INTO public.knowledge_embeddings(project_id,version_id,binding,dimensions,embedding)
 SELECT project_id,id,$3,$4,$5::text::public.vector FROM public.knowledge_live
 WHERE project_id=$1 AND id=$2 AND status='active'
 AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 ON CONFLICT DO NOTHING`, idx.ProjectID, id, idx.Binding, idx.Dimensions, string(raw))
		if err != nil {
			return id, err
		}
		after = id
	}
	if len(ids) < 8 {
		return 0, nil
	}
	return after, nil
}

// A missing extension, partial backfill, or failed request cannot block local
// recall. These scores are only candidates. Eligibility is checked again in
// the same statement as the receipt, including after a concurrent withdrawal.
func (s *AegissStore) knowledgeSemantic(ctx context.Context, p int64, idx *KnowledgeIndex, input string) ([]int64, []float64) {
	if idx == nil || idx.ProjectID != p || input == "" || idx.BackingOff() {
		return nil, nil
	}
	deadline := time.Now().Add(4 * time.Second)
	call, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var ready bool
	if err := s.pool.QueryRowContext(call, `SELECT coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 AND EXISTS(SELECT 1`+knowledgeIndexed+` AND e.version_id IS NOT NULL)`, p, idx.Binding, idx.Dimensions).Scan(&ready); err != nil || !ready {
		return nil, nil
	}
	vec, err := idx.embed(ctx, time.Until(deadline), input)
	if err != nil {
		return nil, nil
	}
	raw, err := json.Marshal(vec)
	if err != nil {
		return nil, nil
	}
	rows, err := s.pool.QueryContext(call, `WITH candidates AS MATERIALIZED (
 SELECT version_id,embedding FROM public.knowledge_embeddings WHERE project_id=$1 AND binding=$2 AND dimensions=$3)
 SELECT version_id,1-(embedding OPERATOR(public.<=>) $4::text::public.vector) AS similarity
 FROM candidates WHERE embedding OPERATOR(public.<=>) $4::text::public.vector <= 0.28`, p, idx.Binding, idx.Dimensions, string(raw))
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	var ids []int64
	var scores []float64
	for rows.Next() {
		var id int64
		var score float64
		if rows.Scan(&id, &score) != nil {
			return nil, nil
		}
		ids = append(ids, id)
		scores = append(scores, score)
	}
	if rows.Err() != nil {
		return nil, nil
	}
	return ids, scores
}
