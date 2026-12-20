package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var ErrKnowledge = errors.New("invalid knowledge record or source")
var ErrMemoryDisabled = errors.New("memory recall disabled")

type KnowledgeSettings struct {
	Recall   bool `json:"recall"`
	Extract  bool `json:"extract"`
	Revision int  `json:"revision"`
}

const knowledgeSettingsSQL = `SELECT coalesce(d.recall,true),coalesce(d.extract,false),coalesce(d.revision,0)
 FROM public.projects p LEFT JOIN public.knowledge_settings d ON d.project_id=p.id WHERE p.id=$1`

func (s *AegissStore) KnowledgeSettings(ctx context.Context, p int64) (k KnowledgeSettings, err error) {
	err = s.pool.QueryRowContext(ctx, knowledgeSettingsSQL, p).Scan(&k.Recall, &k.Extract, &k.Revision)
	return
}

// Lock the domain first, including legacy domains without a settings row. Read
// the switches in a new snapshot after any concurrent change has committed.
func lockKnowledgeSettings(ctx context.Context, tx *sql.Tx, p int64) (k KnowledgeSettings, err error) {
	if _, err = tx.ExecContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR NO KEY UPDATE`, p); err != nil {
		return
	}
	err = tx.QueryRowContext(ctx, knowledgeSettingsSQL, p).Scan(&k.Recall, &k.Extract, &k.Revision)
	return
}

func (s *AegissStore) SaveKnowledgeSettings(ctx context.Context, p int64, k KnowledgeSettings) (KnowledgeSettings, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return k, err
	}
	defer tx.Rollback()
	prev, err := lockKnowledgeSettings(ctx, tx, p)
	if err != nil {
		return k, err
	}
	if prev.Revision != k.Revision {
		return k, ErrAegissStale
	}
	if !k.Recall && k.Extract && !prev.Extract {
		return k, ErrMemoryDisabled
	}
	if k.Revision == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO public.knowledge_settings(project_id,recall,extract)
 SELECT id,$2,$3 FROM public.projects WHERE id=$1 ON CONFLICT DO NOTHING RETURNING revision`, p, k.Recall, k.Extract).Scan(&k.Revision)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE public.knowledge_settings SET recall=$2,extract=$3,revision=revision+1 WHERE project_id=$1 AND revision=$4 RETURNING revision`, p, k.Recall, k.Extract, k.Revision).Scan(&k.Revision)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrAegissStale
	}
	if err != nil {
		return k, err
	}
	if !k.Recall || !prev.Recall {
		if err := resetAuditSchedule(ctx, tx, p, k.Recall); err != nil {
			return k, err
		}
	}
	return k, tx.Commit()
}

type KnowledgeForm struct {
	Scope         KnowledgeScope `json:"scope"`
	StartsAt      *time.Time     `json:"starts_at"`
	Aliases       []string       `json:"aliases"`
	ObjectAliases []string       `json:"object_aliases"`
	Kind          string         `json:"kind"`
	Subject       string         `json:"subject"`
	Predicate     string         `json:"predicate"`
	ObjectKind    string         `json:"object_kind"`
	Object        string         `json:"object"`
	Category      string         `json:"category"`
	Body          string         `json:"body"`
	Evidence      string         `json:"evidence"`
	Applies       string         `json:"applies"`
	ExpiresAt     *time.Time     `json:"expires_at"`
	SourceTask    int64          `json:"source_task"`
	Artifact      int64          `json:"artifact_id"`
}

// KnowledgeCandidate contains only the extracted data needed to draft a review.
type KnowledgeCandidate struct {
	Category string `json:"category"`
	Body     string `json:"body"`
	Evidence string `json:"evidence"`
}

func (s *AegissStore) PendingKnowledge(ctx context.Context, project, version int64) (c KnowledgeCandidate, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT category,body,evidence FROM public.knowledge_versions
 WHERE project_id=$1 AND id=$2 AND state='pending'`, project, version).Scan(&c.Category, &c.Body, &c.Evidence)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrAegissStale
	}
	return
}

func normalizeAliases(names []string, entity string, clean func(string) string) ([]string, error) {
	if entity == "" && len(names) > 0 {
		return nil, ErrKnowledge
	}
	return normalizeKnowledgeTerms(names, entity, clean)
}
func normalizeKnowledgeTerms(names []string, entity string, clean func(string) string) ([]string, error) {
	if len(names) > 12 {
		return nil, ErrKnowledge
	}
	out := make([]string, 0, len(names))
	seen := map[string]bool{strings.ToLower(entity): true}
	for _, name := range names {
		if clean != nil {
			name = clean(name)
		}
		name = strings.Join(strings.Fields(name), " ")
		if name == "" || utf8.RuneCountInString(name) > 96 || strings.ContainsRune(name, 0) {
			return nil, ErrKnowledge
		}
		key := strings.ToLower(name)
		if !seen[key] {
			seen[key] = true
			out = append(out, name)
		}
	}
	return out, nil
}

func (f *KnowledgeForm) Normalize(clean func(string) string) error {
	if err := f.Scope.Normalize(clean); err != nil {
		return err
	}
	if f.StartsAt != nil && f.ExpiresAt != nil && !f.StartsAt.Before(*f.ExpiresAt) {
		return ErrKnowledge
	}
	for field, limit := range map[*string]int{&f.Subject: 96, &f.Predicate: 96, &f.Object: 96, &f.Kind: 32, &f.ObjectKind: 32, &f.Body: 1600, &f.Evidence: 800, &f.Applies: 96} {
		*field = strings.TrimSpace(*field)
		if clean != nil {
			*field = clean(*field)
		}
		if utf8.RuneCountInString(*field) > limit || strings.ContainsRune(*field, 0) {
			return ErrKnowledge
		}
	}
	for _, field := range []*string{&f.Subject, &f.Object, &f.Predicate, &f.Applies, &f.Kind, &f.ObjectKind} {
		*field = strings.Join(strings.Fields(*field), " ")
	}
	var err error
	if f.Aliases, err = normalizeAliases(f.Aliases, f.Subject, clean); err != nil {
		return err
	}
	if f.ObjectAliases, err = normalizeAliases(f.ObjectAliases, f.Object, clean); err != nil {
		return err
	}
	if f.Category == "" {
		f.Category = "fact"
	}
	switch f.Category {
	case "fact", "convention", "preference", "decision", "lesson", "warning", "exception":
	default:
		return ErrKnowledge
	}
	for _, v := range f.Scope.Exclude {
		if strings.EqualFold(f.Applies, v) {
			return ErrKnowledge
		}
	}
	if f.Object == "" {
		f.ObjectKind = ""
	}
	if f.Subject == "" || f.Predicate == "" || f.Body == "" || f.Evidence == "" || f.SourceTask < 0 || f.Artifact < 0 {
		return ErrKnowledge
	}
	return nil
}

func knowledgeEntity(ctx context.Context, tx *sql.Tx, p int64, kind, name string) (id int64, err error) {
	if name == "" {
		return 0, nil
	}
	if kind == "" {
		kind = "concept"
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO public.knowledge_entities AS e(project_id,kind,label,canonical)
 VALUES($1,$2,$3,$4) ON CONFLICT(project_id,kind,canonical) DO UPDATE SET label=e.label RETURNING id`,
		p, strings.ToLower(kind), name, strings.ToLower(name)).Scan(&id)
	return
}

// Each correction or approval creates an immutable successor. Updating the old
// state first also acts as the compare-and-swap for concurrent review decisions.
func (s *AegissStore) VerifyKnowledge(ctx context.Context, p, prior int64, f KnowledgeForm) (int64, error) {
	if err := f.Normalize(nil); err != nil {
		return 0, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id, node int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, p).Scan(&id); err != nil {
		return 0, err
	}
	if err = alignKnowledge(ctx, tx, p, &f); err != nil {
		return 0, err
	}
	scope, err := json.Marshal(f.Scope)
	if err != nil {
		return 0, err
	}
	version := 1
	if prior > 0 {
		err = tx.QueryRowContext(ctx, `UPDATE public.knowledge_versions SET state='superseded',decided_at=now(),features=NULL
 WHERE project_id=$1 AND id=$2 AND state IN ('pending','verified')
 RETURNING version+1,coalesce(source_task,0),coalesce(source_node,0),coalesce(artifact_id,0)`, p, prior).Scan(&version, &f.SourceTask, &node, &f.Artifact)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrAegissStale
		}
		if err != nil {
			return 0, err
		}
	}
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT ($2::bigint=0 OR EXISTS(SELECT 1 FROM public.explorations WHERE project_id=$1 AND id=$2))
 AND ($3::bigint=0 OR EXISTS(SELECT 1 FROM public.domain_artifacts WHERE project_id=$1 AND id=$3 AND withdrawn_at IS NULL
 AND ($2=0 OR source_task IS NULL OR source_task=$2)))
 AND ($4::bigint=0 OR EXISTS(SELECT 1 FROM public.exploration_nodes WHERE exploration_id=$2 AND id=$4 AND kind='fact' AND state='confirmed'))`, p, f.SourceTask, f.Artifact, node).Scan(&valid)
	if err != nil {
		return 0, err
	}
	if !valid {
		return 0, ErrKnowledge
	}
	subject, err := knowledgeEntity(ctx, tx, p, f.Kind, f.Subject)
	if err != nil {
		return 0, err
	}
	object, err := knowledgeEntity(ctx, tx, p, f.ObjectKind, f.Object)
	if err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO public.knowledge_versions
 (project_id,prior,version,subject_id,object_id,predicate,category,body,applies,evidence,expires_at,source_task,source_node,artifact_id,state,features,decided_at,aliases,object_aliases,scope,starts_at)
 VALUES($1,NULLIF($2::bigint,0),$3,$4,NULLIF($5::bigint,0),$6,$7,$8,$9,$10,$11,NULLIF($12::bigint,0),NULLIF($13::bigint,0),NULLIF($14::bigint,0),'verified',$15,now(),$16,$17,$18::jsonb,$19) RETURNING id`,
		p, prior, version, subject, object, f.Predicate, f.Category, f.Body, f.Applies, f.Evidence, f.ExpiresAt, f.SourceTask, node, f.Artifact, knowledgeVector(f.Subject+" "+f.Predicate+" "+f.Object+" "+f.Body), f.Aliases, f.ObjectAliases, string(scope), f.StartsAt).Scan(&id)
	if err != nil {
		return 0, err
	}
	if f.Category != "exception" {
		_, err = tx.ExecContext(ctx, `INSERT INTO public.knowledge_audit_runs(project_id,origin,target,upper_id,ai_enabled)
 SELECT project_id,'change',$2,$2,ai_enabled FROM public.knowledge_audit_settings WHERE project_id=$1 AND on_change
 AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)`, p, id)
		if err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *AegissStore) CloseKnowledge(ctx context.Context, p, id int64, reject bool) error {
	old, next := "verified", "withdrawn"
	if reject {
		old, next = "pending", "rejected"
	}
	err := s.pool.QueryRowContext(ctx, `UPDATE public.knowledge_versions SET state=$4,decided_at=now(),features=NULL
 WHERE project_id=$1 AND id=$2 AND state=$3 RETURNING id`, p, id, old, next).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}

// Select only observed facts with evidence. Do not mine messages, prompts,
// constraints, or raw output. Replays never reopen a rejected candidate.
func extractKnowledge(ctx context.Context, tx *sql.Tx, p, task int64, automatic bool) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO public.knowledge_versions(project_id,source_task,source_node,category,body,evidence,state)
 SELECT e.project_id,e.id,n.id,CASE WHEN e.status='achieved' THEN 'fact' ELSE 'warning' END,
 left(n.payload->>'summary',1600),left(n.payload->>'evidence',800),'pending'
 FROM public.explorations e JOIN public.exploration_nodes n ON n.exploration_id=e.id AND n.revision=e.revision
 WHERE (n.attempt_id=0 OR EXISTS(SELECT FROM public.exploration_attempts a WHERE a.id=n.attempt_id AND a.state='done')) AND e.id=$2 AND ($1::bigint=0 OR e.project_id=$1) AND e.status IN ('achieved','failed','cancelled')
 AND (NOT $3 OR EXISTS(SELECT 1 FROM public.knowledge_settings WHERE project_id=e.project_id AND recall AND extract FOR SHARE))
 AND n.kind='fact' AND n.state='confirmed' AND coalesce(n.payload->>'confidence','observed') IN ('observed','')
 AND btrim(n.payload->>'summary')<>'' AND btrim(n.payload->>'evidence')<>''
 AND NOT EXISTS(SELECT 1 FROM public.knowledge_versions v WHERE v.source_node=n.id AND v.prior IS NULL)
 ORDER BY n.id LIMIT 50 ON CONFLICT DO NOTHING`, p, task, automatic)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *AegissStore) ExtractKnowledge(ctx context.Context, p, task int64) (int64, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM public.explorations WHERE project_id=$1 AND id=$2`, p, task).Scan(&status); err != nil {
		return 0, err
	}
	if status == "open" || status == "paused" {
		return 0, ErrKnowledge
	}
	n, err := extractKnowledge(ctx, tx, p, task, false)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// Local character unigram/bigram feature hashing. Cosine similarity is a
// ranking signal, never authority to cross a scope.
func knowledgeVector(text string) []float32 {
	v := make([]float32, 512)
	var prev uint32
	for _, r := range strings.ToLower(text) {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			prev = 0
			continue
		}
		c := uint32(r)
		v[(c*2654435761)>>24]++
		if prev != 0 {
			v[256+((prev*2246822519^c*3266489917)>>24)] += 2
		}
		prev = c
	}
	var norm float64
	for _, x := range v {
		norm += float64(x * x)
	}
	if norm > 0 {
		for i := range v {
			v[i] /= float32(math.Sqrt(norm))
		}
	}
	return v
}

// Require corroborating Chinese bigrams for automatic fuzzy matches.
// A hashed character collision alone must never be sufficient.
func knowledgeTerms(text string) []string {
	seen := map[string]bool{}
	terms := []string{}
	var prev rune
	for _, r := range text {
		if !unicode.Is(unicode.Han, r) {
			prev = 0
			continue
		}
		if prev != 0 {
			term := string([]rune{prev, r})
			if !seen[term] {
				terms = append(terms, term)
				seen[term] = true
			}
			if len(terms) >= 128 {
				break
			}
		}
		prev = r
	}
	return terms
}

type KnowledgeQuery struct {
	Index                    *KnowledgeIndex `json:"-"`
	Query, Status, Mode      string
	Before, Entity, Task, ID int64
}

type KnowledgeReader struct {
	Task, Conversation int64
	Role, Context      string
	Auto               bool
}

// Only owner requests may browse the review queue or historic revisions.
// Both the graph and summary are projections over the same live version rows.
func (s *AegissStore) Knowledge(ctx context.Context, p int64, q KnowledgeQuery, reader *KnowledgeReader) (json.RawMessage, error) {
	if p <= 0 || len(q.Query) > 2048 || strings.ContainsRune(q.Query, 0) {
		return nil, ErrKnowledge
	}
	var err error
	var task, conv int64
	var scope, role, channel string
	limit := 40
	if reader != nil {
		task, conv, role, scope = reader.Task, reader.Conversation, reader.Role, reader.Context
		if task > 0 && conv == 0 {
			var goal string
			if err = s.pool.QueryRowContext(ctx, `SELECT goal FROM public.explorations WHERE project_id=$1 AND id=$2`, p, task).Scan(&goal); err != nil {
				return nil, err
			}
			scope = goal + " " + scope
		} else if conv > 0 && task == 0 {
			if err = s.pool.QueryRowContext(ctx, `SELECT id FROM public.conversations WHERE project_id=$1 AND id=$2 AND agent_key=$3`, p, conv, role).Scan(&conv); err != nil {
				return nil, err
			}
		} else {
			return nil, ErrKnowledge
		}
		scope = strings.Join(strings.Fields(scope), " ")
		q.Status = "active"
		channel = "search"
		limit = 6
		if reader.Auto {
			channel = "context"
			limit = 4
			q.Query = scope
		}
	}
	if q.Status == "" || q.Mode == "graph" || q.Mode == "summary" || q.Mode == "vector" || q.Mode == "text" {
		q.Status = "active"
	}
	if q.Mode == "summary" {
		limit = 10
	}
	q.Query = strings.TrimSpace(q.Query)
	var ids []int64
	var scores []float64
	if q.Status == "active" && (q.Mode == "" || q.Mode == "hybrid") {
		ids, scores = s.knowledgeSemantic(ctx, p, q.Index, q.Query)
	}
	// Receipts and results share one statement snapshot. Include no raw goal,
	// private task notes, or query in the usage log.
	var out json.RawMessage
	err = s.pool.QueryRowContext(ctx, knowledgeRecallSQL,
		p, q.Query, q.Status, q.Before, q.Entity, q.Task, q.ID, channel, scope, knowledgeVector(q.Query), q.Mode, limit, task, conv, role, ids, scores, knowledgeTerms(q.Query), knowledgeSignals(scope)).Scan(&out)
	return out, err
}

// Rank each version once. Exact names and approved aliases take precedence
// over partial matches. Applicability always uses the original scope ($9).
const knowledgeRecallSQL = `WITH eligible AS MATERIALIZED (
 SELECT k.id,k.version,k.prior,k.subject_id,k.kind,k.subject,k.predicate,k.object_id,k.object_kind,k.object,
 k.category,k.applies,k.expires_at,k.body,k.evidence,k.state,k.status,k.source_task,k.source_node,k.artifact_id,
 k.created_at,k.decided_at,v.aliases,v.object_aliases,k.starts_at,k.scope,k.relation_key,
 CASE WHEN $8<>'' THEN ARRAY(SELECT DISTINCT t FROM jsonb_array_elements_text(
 coalesce(k.scope->'task_types','[]')||coalesce(k.scope->'scenarios','[]')||coalesce(k.scope->'operations','[]')) t
 WHERE public.knowledge_mentions($19,t) ORDER BY t) END AS hints,
 CASE WHEN $8<>'' THEN CASE
 WHEN $15='planner' THEN k.category IN ('convention','decision','lesson','warning')
 WHEN $15 LIKE 'worker%' THEN k.category IN ('fact','lesson','warning')
 WHEN $15='main' THEN k.category IN ('convention','preference','decision')
 ELSE k.category IN ('preference','fact') END ELSE false END AS role_match,
 CASE WHEN $8<>'' THEN public.knowledge_mentions($2,k.predicate) ELSE false END AS predicate_match,
 CASE WHEN $2='' OR $3<>'active' OR $11 IN ('graph','summary','text') THEN 0 ELSE
 (SELECT sum(x*y) FROM unnest(k.features,$10::real[]) v(x,y)) END AS cosine,
 ($2<>'' AND (strpos(lower(concat_ws(' ',k.subject,k.predicate,k.object,k.body)),lower($2))>0 OR
 to_tsvector('simple',k.predicate||' '||k.body) @@ plainto_tsquery('simple',$2))) AS lexical
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 WHERE k.project_id=$1 AND ($3='all' OR k.status=$3)
 AND ($5::bigint=0 OR k.subject_id=$5 OR k.object_id=$5)
 AND ($6::bigint=0 OR k.source_task=$6 OR EXISTS(SELECT 1 FROM public.knowledge_uses u WHERE u.project_id=$1 AND u.version_id=k.id AND u.exploration_id=$6))
 AND ($7::bigint=0 OR k.id=$7)
 AND ($8='' OR (coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 AND public.knowledge_in_scope($9,k.applies,k.scope)
 AND NOT EXISTS (
  SELECT 1 FROM public.knowledge_live x WHERE x.project_id=$1 AND x.status='active'
    AND x.subject_id=k.subject_id AND x.relation_key=k.relation_key
    AND public.knowledge_in_scope($9,x.applies,x.scope)
    AND (x.body,x.object_id) IS DISTINCT FROM (k.body,k.object_id)
 )))
 ), names AS (
 SELECT subject_id AS entity,unnest(aliases) AS label FROM eligible WHERE $2<>''
 UNION ALL
 SELECT object_id,unnest(object_aliases) FROM eligible WHERE $2<>''
 ), unambiguous AS (
 SELECT lower(label) AS label FROM names
 WHERE $8<>'' AND public.knowledge_mentions($2,label)
 GROUP BY lower(label) HAVING count(DISTINCT entity)=1
 ), matched AS MATERIALIZED (
 SELECT DISTINCT ON (entity) entity,label FROM names
 WHERE $3='active' AND public.knowledge_mentions($2,label)
 AND ($8='' OR lower(label) IN (SELECT label FROM unambiguous))
 ORDER BY entity,length(label) DESC,label
 ), signals AS MATERIALIZED (
 SELECT e.*,s.similarity,
 CASE WHEN public.knowledge_mentions($2,subject) THEN subject
      WHEN public.knowledge_mentions($2,object) THEN object END AS entity_match,
 coalesce(a.label,b.label) AS alias_match,
 CASE WHEN $8='context' AND cosine>=0.32 THEN
   (SELECT count(*) FROM unnest($18::text[]) t(term) WHERE strpos(concat_ws(' ',subject,object,predicate,body),term)>0)>=2
 ELSE false END AS near_text
 FROM eligible e
 LEFT JOIN matched a ON a.entity=e.subject_id LEFT JOIN matched b ON b.entity=e.object_id
 LEFT JOIN unnest($16::bigint[],$17::float8[]) s(version_id,similarity) ON s.version_id=e.id
 ), neighbors AS MATERIALIZED (
 SELECT DISTINCT unnest(ARRAY[subject_id,object_id]) AS entity FROM signals
 WHERE $8='context' AND (entity_match IS NOT NULL OR alias_match IS NOT NULL)
 ), scored AS (
 SELECT *,CASE
 WHEN $11='vector' THEN CASE WHEN cosine>=0.32 THEN 'character' END
 WHEN $8<>'context' AND $2='' THEN CASE WHEN $7>0 THEN 'version' WHEN $5>0 THEN 'graph' ELSE 'list' END
 WHEN entity_match IS NOT NULL THEN 'entity'
 WHEN alias_match IS NOT NULL THEN 'alias'
 WHEN lexical AND ($8<>'context' OR cardinality($18::text[])>=3) THEN 'text'
 WHEN similarity IS NOT NULL THEN 'semantic'
 WHEN near_text AND (subject_id IN (SELECT entity FROM neighbors) OR object_id IN (SELECT entity FROM neighbors)) THEN 'graph'
 WHEN (near_text AND cosine>=0.58) OR ($8<>'context' AND cosine>=0.45) THEN 'character'
 END AS route
 FROM signals
 ), unique_hits AS (
 SELECT *,row_number() OVER(PARTITION BY CASE WHEN $8='' THEN id END,subject_id,relation_key,object_id,body,category,applies,scope
 ORDER BY CASE route WHEN 'entity' THEN 4 WHEN 'alias' THEN 3 WHEN 'text' THEN 2 ELSE 0 END DESC, id DESC) AS copy_no
 FROM scored WHERE route IS NOT NULL
 ), ranked AS MATERIALIZED (
 SELECT *,jsonb_strip_nulls(jsonb_build_object('kind',route,
 'hints',CASE WHEN cardinality(hints)>0 THEN hints END,
 'role_match',nullif(role_match,false),'predicate_match',nullif(predicate_match,false),
 'label',CASE route WHEN 'entity' THEN entity_match WHEN 'alias' THEN alias_match END,
 'semantic',round(similarity::numeric,4),
 'character',CASE WHEN route='character' OR (route='graph' AND near_text) THEN round(cosine::numeric,4) END)) AS reason,
 row_number() OVER(ORDER BY
 CASE route WHEN 'entity' THEN 4 WHEN 'alias' THEN 3 WHEN 'text' THEN 2 ELSE 0 END DESC,
 (least(coalesce(cardinality(hints),0),3)*0.15+predicate_match::int*0.18+role_match::int*0.08+
 coalesce(similarity,0)*0.8+coalesce(cosine,0)*0.2) DESC,id DESC) AS position
 FROM unique_hits WHERE copy_no=1
 ), hits AS MATERIALIZED (
 SELECT * FROM ranked WHERE $4::bigint=0 OR position>(SELECT position FROM ranked WHERE id=$4)
 ORDER BY position LIMIT $12
 ), receipts AS (
 INSERT INTO public.knowledge_uses(project_id,version_id,exploration_id,conversation_id,role,channel,reason)
 SELECT $1,id,NULLIF($13::bigint,0),NULLIF($14::bigint,0),$15,$8,reason FROM hits WHERE $8<>''
 )
 SELECT coalesce(json_agg((to_jsonb(h)
 - CASE WHEN $8='' THEN ARRAY[]::text[] ELSE ARRAY['aliases','object_aliases'] END
 - ARRAY['hints','role_match','predicate_match','copy_no','relation_key','lexical','cosine','position','route','entity_match','alias_match','similarity','near_text']) ||
 CASE WHEN $11='summary' THEN jsonb_build_object('body',left(body,140),'evidence',NULL,'truncated',length(body)>140)
 WHEN $8='context' THEN jsonb_build_object('body',left(body,480),'evidence',left(evidence,180),'truncated',length(body)>480 OR length(evidence)>180)
 ELSE '{}'::jsonb END ORDER BY position),'[]') FROM hits h`

func (s *AegissStore) KnowledgeUses(ctx context.Context, p, id, before int64) (json.RawMessage, error) {
	var out json.RawMessage
	err := s.pool.QueryRowContext(ctx, `SELECT coalesce(json_agg(x),'[]') FROM (
 SELECT id,version_id,exploration_id,conversation_id,role,channel,created_at,reason FROM public.knowledge_uses
 WHERE project_id=$1 AND version_id=$2 AND ($3::bigint=0 OR id<$3) ORDER BY id DESC LIMIT 50) x`, p, id, before).Scan(&out)
	return out, err
}
