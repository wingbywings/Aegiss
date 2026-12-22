package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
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
	if !k.Recall || !k.Extract {
		if _, err = tx.ExecContext(ctx, `UPDATE public.knowledge_extractions SET state='cancelled',lease=lease+1 WHERE project_id=$1 AND state IN ('queued','running') AND (automatic OR NOT $2)`, p, k.Recall); err != nil {
			return k, err
		}
	}
	if !k.Recall || !prev.Recall {
		if err := resetAuditSchedule(ctx, tx, p, k.Recall); err != nil {
			return k, err
		}
	}
	return k, tx.Commit()
}

type KnowledgeForm struct {
	Scope               KnowledgeScope `json:"scope"`
	StartsAt            *time.Time     `json:"starts_at"`
	Aliases             []string       `json:"aliases"`
	ObjectAliases       []string       `json:"object_aliases"`
	DistinctNames       []string       `json:"distinct_names"`
	ObjectDistinctNames []string       `json:"object_distinct_names"`
	Kind                string         `json:"kind"`
	Subject             string         `json:"subject"`
	Predicate           string         `json:"predicate"`
	ObjectKind          string         `json:"object_kind"`
	Object              string         `json:"object"`
	Category            string         `json:"category"`
	Body                string         `json:"body"`
	Evidence            string         `json:"evidence"`
	Applies             string         `json:"applies"`
	ExpiresAt           *time.Time     `json:"expires_at"`
	SourceTask          int64          `json:"source_task"`
	Artifact            int64          `json:"artifact_id"`
}

// KnowledgeCandidate contains only the extracted data needed to draft a review.
type KnowledgeCandidate struct {
	Category string `json:"category"`
	Body     string `json:"body"`
	Evidence string `json:"evidence"`
}

func (s *AegissStore) PendingKnowledge(ctx context.Context, project, version int64) (c KnowledgeCandidate, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT category,body,evidence FROM public.knowledge_versions
 WHERE project_id=$1 AND id=$2 AND state='pending' AND public.knowledge_sources_valid(project_id,source_task,extraction_sources)`, project, version).Scan(&c.Category, &c.Body, &c.Evidence)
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

func normalizeDistinctNames(names []string, entity string, aliases []string, clean func(string) string) ([]string, error) {
	if entity == "" && len(names) > 0 {
		return nil, ErrKnowledge
	}
	result, err := normalizeKnowledgeTerms(names, "", clean)
	if err != nil {
		return nil, err
	}
	for _, name := range result {
		if strings.EqualFold(name, entity) || slices.ContainsFunc(aliases, func(alias string) bool { return strings.EqualFold(alias, name) }) {
			return nil, ErrKnowledge
		}
	}
	return result, nil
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
	if f.DistinctNames, err = normalizeDistinctNames(f.DistinctNames, f.Subject, f.Aliases, clean); err != nil {
		return err
	}
	if f.ObjectDistinctNames, err = normalizeDistinctNames(f.ObjectDistinctNames, f.Object, f.ObjectAliases, clean); err != nil {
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
	var sources []byte
	var correction sql.NullInt64
	version := 1
	if prior > 0 {
		err = tx.QueryRowContext(ctx, `UPDATE public.knowledge_versions SET state='superseded',decided_at=now(),features=NULL
 WHERE project_id=$1 AND id=$2 AND state IN ('pending','verified') AND public.knowledge_sources_valid(project_id,source_task,extraction_sources)
 RETURNING version+1,coalesce(source_task,0),coalesce(source_node,0),coalesce(artifact_id,0),extraction_sources,correction_of`, p, prior).Scan(&version, &f.SourceTask, &node, &f.Artifact, &sources, &correction)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrAegissStale
		}
		if err != nil {
			return 0, err
		}
	}
	if correction.Valid {
		// A later grounded review can corroborate the same pending correction
		// with another fact in the source task (including another revision).
		// Keep these sources on the approved successor as well as in feedback.
		sources, err = correctionSources(ctx, tx, p, prior, f.SourceTask, sources)
		if err != nil {
			return 0, err
		}
		res, e := tx.ExecContext(ctx, `UPDATE public.knowledge_versions SET state='superseded',decided_at=now(),features=NULL WHERE project_id=$1 AND id=$2 AND state='verified'`, p, correction.Int64)
		if e != nil {
			return 0, e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return 0, e
		}
		if n != 1 {
			return 0, ErrAegissStale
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
 (project_id,prior,version,subject_id,object_id,predicate,category,body,applies,evidence,expires_at,source_task,source_node,artifact_id,state,features,decided_at,aliases,object_aliases,scope,starts_at,extraction_sources,distinct_names,object_distinct_names)
 VALUES($1,NULLIF($2::bigint,0),$3,$4,NULLIF($5::bigint,0),$6,$7,$8,$9,$10,$11,NULLIF($12::bigint,0),NULLIF($13::bigint,0),NULLIF($14::bigint,0),'verified',$15,now(),$16,$17,$18::jsonb,$19,$20,$21,$22) RETURNING id`,
		p, prior, version, subject, object, f.Predicate, f.Category, f.Body, f.Applies, f.Evidence, f.ExpiresAt, f.SourceTask, node, f.Artifact, knowledgeVector(f.Subject+" "+f.Predicate+" "+f.Object+" "+f.Body), f.Aliases, f.ObjectAliases, string(scope), f.StartsAt, sources, f.DistinctNames, f.ObjectDistinctNames).Scan(&id)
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

// MergeKnowledgeCandidate archives a redundant pending proposal and retains
// its own evidence and the version chosen by the reviewer. A correction must
// be reviewed through VerifyKnowledge so that its supersession is atomic.
func (s *AegissStore) MergeKnowledgeCandidate(ctx context.Context, project, candidate, target int64) error {
	if project <= 0 || candidate <= 0 || target <= 0 || candidate == target {
		return ErrKnowledge
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, project).Scan(&locked); err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `UPDATE public.knowledge_versions SET state='superseded',merged_into=$3,decided_at=now(),features=NULL
 WHERE project_id=$1 AND id=$2 AND state='pending' AND correction_of IS NULL
 AND EXISTS(SELECT FROM public.knowledge_live WHERE project_id=$1 AND id=$3 AND status='active') RETURNING id`, project, candidate, target).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	return tx.Commit()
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
	Focus              string
	FocusDetail        string
	Auto               bool
}

// Only owner requests may browse the review queue or historic revisions.
// Both the graph and summary are projections over the same live version rows.
func (s *AegissStore) Knowledge(ctx context.Context, p int64, q KnowledgeQuery, reader *KnowledgeReader) (json.RawMessage, error) {
	if p <= 0 || len(q.Query) > 2048 || strings.ContainsRune(q.Query, 0) {
		return nil, ErrKnowledge
	}
	var err error
	var task, conv, rev, attempt int64
	var scope, role, channel, focus, focusDetail string
	limit := 40
	if reader != nil {
		task, conv, role, scope = reader.Task, reader.Conversation, reader.Role, reader.Context
		if task > 0 && conv == 0 {
			var goal string
			if err = s.pool.QueryRowContext(ctx, `SELECT goal,revision FROM public.explorations WHERE project_id=$1 AND id=$2`, p, task).Scan(&goal, &rev); err != nil {
				return nil, err
			}
			if r := ExecutionRevision(ctx); r > 0 && r != rev {
				return nil, ErrAegissStale
			}
			attempt = ExecutionAttempt(ctx)
			scope = goal + " " + scope
		} else if conv > 0 && task == 0 {
			if err = s.pool.QueryRowContext(ctx, `SELECT id FROM public.conversations WHERE project_id=$1 AND id=$2 AND agent_key=$3`, p, conv, role).Scan(&conv); err != nil {
				return nil, err
			}
		} else {
			return nil, ErrKnowledge
		}
		if strings.HasPrefix(role, "worker") {
			title := strings.Join(strings.Fields(reader.Focus), " ")
			detail := strings.Join(strings.Fields(reader.FocusDetail), " ")
			scope += " " + title + " " + detail
			if reader.Auto {
				focus, focusDetail = title, detail
			}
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
		query := q.Query
		if focus != "" {
			query = focus
		} else if focusDetail != "" {
			query = focusDetail
		}
		ids, scores = s.knowledgeSemantic(ctx, p, q.Index, query)
	}
	// Receipts and results share one statement snapshot. Include no raw goal,
	// private task notes, or query in the usage log.
	var out json.RawMessage
	err = s.pool.QueryRowContext(ctx, knowledgeRecallSQL,
		p, q.Query, q.Status, q.Before, q.Entity, q.Task, q.ID, channel, scope, knowledgeVector(q.Query), q.Mode, limit, task, conv, role, ids, scores, knowledgeTerms(q.Query), knowledgeSignals(scope), focus, knowledgeSignals(focus), knowledgeVector(focus), focusDetail, knowledgeSignals(focusDetail), knowledgeVector(focusDetail), rev, attempt).Scan(&out)
	return out, err
}

// Rank each version once. Exact names and approved aliases take precedence
// over partial matches. Applicability always uses the original scope ($9).
const knowledgeRecallSQL = `WITH eligible AS MATERIALIZED (
 SELECT k.id,k.version,k.prior,k.subject_id,k.kind,k.subject,k.predicate,k.object_id,k.object_kind,k.object,
 k.category,k.applies,k.expires_at,k.body,k.evidence,k.state,k.status,k.source_task,k.source_node,k.artifact_id,
 k.created_at,k.decided_at,CASE WHEN $8='' THEN v.extraction_sources END AS sources,CASE WHEN $8='' THEN v.merged_into END AS merged_into,v.aliases,v.object_aliases,v.distinct_names,v.object_distinct_names,k.starts_at,k.scope,k.relation_key,
 CASE WHEN $8<>'' THEN ARRAY(SELECT DISTINCT t FROM jsonb_array_elements_text(
 coalesce(k.scope->'task_types','[]')||coalesce(k.scope->'scenarios','[]')||coalesce(k.scope->'operations','[]')) t
 WHERE public.knowledge_mentions($19,t) ORDER BY t) END AS hints,
 CASE WHEN $8<>'' THEN CASE
 WHEN $15='planner' THEN k.category IN ('convention','decision','lesson','warning')
 WHEN $15 LIKE 'worker%' THEN k.category IN ('fact','convention','lesson','warning')
 WHEN $15='main' THEN k.category IN ('convention','preference','decision')
 ELSE k.category IN ('preference','fact') END ELSE false END AS role_match,
 CASE WHEN $8<>'' THEN public.knowledge_mentions($2,k.predicate) ELSE false END AS predicate_match,
 k.features,
 CASE WHEN $2='' OR $3<>'active' OR $11 IN ('graph','summary','text') THEN 0 ELSE
 (SELECT sum(x*y) FROM unnest(k.features,$10::real[]) v(x,y)) END AS cosine,
 ($2<>'' AND (strpos(lower(concat_ws(' ',k.subject,k.predicate,k.object,k.body)),lower($2))>0 OR
 to_tsvector('simple',k.predicate||' '||k.body) @@ plainto_tsquery('simple',$2))) AS lexical
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 WHERE k.project_id=$1 AND ($3='all' OR k.status=$3)
 AND ($5::bigint=0 OR k.subject_id=$5 OR k.object_id=$5)
 AND ($6::bigint=0 OR k.source_task=$6 OR EXISTS(SELECT 1 FROM public.knowledge_uses u WHERE u.project_id=$1 AND u.version_id=k.id AND u.exploration_id=$6))
 AND ($7::bigint=0 OR k.id=$7)
 AND ($13::bigint=0 OR EXISTS(SELECT FROM public.explorations x WHERE x.project_id=$1 AND x.id=$13 AND x.revision=$26
 AND ($27::bigint=0 OR EXISTS(SELECT FROM public.exploration_attempts a WHERE a.exploration_id=x.id AND a.revision=x.revision AND a.id=$27 AND a.state='running'))))
 AND ($8='' OR (coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 AND public.knowledge_in_scope($9,k.applies,k.scope)
 AND NOT EXISTS (
  SELECT 1 FROM public.knowledge_live x WHERE x.project_id=$1 AND x.status='active'
    AND x.subject_id=k.subject_id AND x.relation_key=k.relation_key
    AND public.knowledge_in_scope($9,x.applies,x.scope)
    AND (x.body,x.object_id) IS DISTINCT FROM (k.body,k.object_id)
 )))
 ), names AS MATERIALIZED (
 SELECT entity,coalesce(min(label) FILTER(WHERE canonical),min(label)) AS label,bool_or(canonical) AS canonical
 FROM (
 SELECT subject_id AS entity,subject AS label,true AS canonical FROM eligible
 UNION ALL SELECT object_id,object,true FROM eligible
 UNION ALL SELECT subject_id,unnest(aliases),false FROM eligible
 UNION ALL SELECT object_id,unnest(object_aliases),false FROM eligible
 ) n WHERE entity IS NOT NULL AND label<>'' AND $2<>'' GROUP BY entity,lower(label)
 ), distinct_labels AS MATERIALIZED (
 SELECT DISTINCT entity,lower(label) AS label FROM (
 SELECT subject_id AS entity,unnest(distinct_names) AS label FROM eligible
 UNION ALL SELECT object_id,unnest(object_distinct_names) FROM eligible
 ) n WHERE entity IS NOT NULL AND label<>'' AND $8<>'' AND $2<>'' AND public.knowledge_mentions($2,label)
 ), mentioned_names AS MATERIALIZED (
 SELECT * FROM names WHERE $8<>'' AND public.knowledge_mentions($2,label)
 ), ambiguous AS (
 SELECT lower(label) AS label FROM mentioned_names GROUP BY lower(label) HAVING count(DISTINCT entity)>1
 ), name_context AS MATERIALIZED (
 SELECT n.*,
 ARRAY(SELECT d.label FROM distinct_labels d WHERE d.entity=n.entity) ||
 ARRAY(SELECT DISTINCT other.label FROM mentioned_names other
 WHERE other.entity<>n.entity AND length(other.label)>length(n.label)
 AND public.knowledge_mentions(other.label,n.label)
 AND NOT EXISTS(SELECT 1 FROM names own WHERE own.entity=n.entity AND lower(own.label)=lower(other.label))) AS masks,
 EXISTS(SELECT 1 FROM ambiguous a WHERE a.label=lower(n.label)) AS ambiguous
 FROM names n WHERE $8<>'' AND n.entity IN (
 SELECT entity FROM mentioned_names UNION SELECT entity FROM distinct_labels)
 ), mention_signals AS MATERIALIZED (
 SELECT n.entity,n.label,n.canonical,
 public.knowledge_mentions(public.knowledge_remove_names($2,n.masks),n.label) AND NOT n.ambiguous AS full_match,
 $20<>'' AND public.knowledge_mentions(public.knowledge_remove_names($20,n.masks),n.label) AND NOT n.ambiguous AS title_match,
 $23<>'' AND public.knowledge_mentions(public.knowledge_remove_names($23,n.masks),n.label) AND NOT n.ambiguous AS detail_match,
 (n.ambiguous AND public.knowledge_mentions($2,n.label)) OR EXISTS(
 SELECT 1 FROM unnest(n.masks) m WHERE public.knowledge_mentions($2,m)) AS full_block,
 $20<>'' AND ((n.ambiguous AND public.knowledge_mentions($20,n.label)) OR EXISTS(
 SELECT 1 FROM unnest(n.masks) m WHERE public.knowledge_mentions($20,m))) AS title_block,
 $23<>'' AND ((n.ambiguous AND public.knowledge_mentions($23,n.label)) OR EXISTS(
 SELECT 1 FROM unnest(n.masks) m WHERE public.knowledge_mentions($23,m))) AS detail_block
 FROM name_context n
 ), matched_title_operations AS MATERIALIZED (
 SELECT e.id,e.subject_id,length(t) AS specificity FROM eligible e
 CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(e.scope->'operations','[]')) t
 WHERE $20<>'' AND length(t)>=3 AND public.knowledge_mentions($21,t)
 ), title_operations AS (
 SELECT count(DISTINCT subject_id) AS subjects,max(specificity) AS specificity FROM matched_title_operations
 WHERE specificity=(SELECT max(specificity) FROM matched_title_operations)
 ), focus_choice AS (
 SELECT coalesce(bool_or(title_match OR title_block),false) OR $23='' OR
 ((SELECT subjects FROM title_operations)=1 AND count(DISTINCT entity) FILTER(WHERE detail_match)<>1) AS use_title
 FROM mention_signals
 ), effective_mentions AS MATERIALIZED (
 SELECT m.*,CASE WHEN c.use_title THEN title_match ELSE detail_match END AS focus_match,
 CASE WHEN c.use_title THEN title_block ELSE detail_block END AS focus_block
 FROM mention_signals m CROSS JOIN focus_choice c
 ), focused_context AS (
 SELECT coalesce(bool_or(focus_match OR focus_block),false) AS has_identity FROM effective_mentions
 ), entity_matches AS MATERIALIZED (
 SELECT entity,
 (array_agg(label ORDER BY length(label) DESC,label) FILTER(WHERE full_match AND canonical))[1] AS direct,
 (array_agg(label ORDER BY length(label) DESC,label) FILTER(WHERE full_match AND NOT canonical))[1] AS alias,
 bool_or(focus_match) AS focus_match,
 (bool_or(full_block) AND NOT bool_or(full_match)) OR
 (bool_or(focus_block) AND NOT bool_or(focus_match)) AS blocked
 FROM effective_mentions GROUP BY entity
 ), signals AS MATERIALIZED (
 SELECT e.*,s.similarity,
 fc.use_title AND (SELECT subjects FROM title_operations)=1 AND EXISTS(
 SELECT 1 FROM matched_title_operations m WHERE m.id=e.id AND m.specificity=(SELECT specificity FROM title_operations)) AS title_operation,
 CASE WHEN $20<>'' OR $23<>'' THEN public.knowledge_mentions(CASE WHEN fc.use_title THEN $20 ELSE $23 END,e.predicate) ELSE false END AS focus_predicate,
 CASE WHEN $20<>'' OR $23<>'' THEN ARRAY(SELECT DISTINCT t FROM jsonb_array_elements_text(
 coalesce(e.scope->'task_types','[]')||coalesce(e.scope->'scenarios','[]')||coalesce(e.scope->'operations','[]')) t
 WHERE public.knowledge_mentions(CASE WHEN fc.use_title THEN $21 ELSE $24 END,t) ORDER BY t) END AS focus_hints,
 CASE WHEN $20<>'' OR $23<>'' THEN
 (SELECT sum(x*y) FROM unnest(e.features,CASE WHEN fc.use_title THEN $22::real[] ELSE $25::real[] END) v(x,y)) END AS focus_cosine,
 CASE WHEN $8<>'' THEN coalesce(a.direct,b.direct)
      WHEN public.knowledge_mentions($2,subject) THEN subject
      WHEN public.knowledge_mentions($2,object) THEN object END AS entity_match,
 CASE WHEN $8<>'' THEN coalesce(a.alias,b.alias)
      ELSE (SELECT label FROM names n WHERE (n.entity=e.subject_id OR n.entity=e.object_id)
         AND NOT n.canonical AND public.knowledge_mentions($2,n.label) ORDER BY length(n.label) DESC,label LIMIT 1) END AS alias_match,
 CASE WHEN $8<>'' AND ($20<>'' OR $23<>'') THEN
  CASE WHEN a.focus_match THEN e.subject_id WHEN b.focus_match THEN e.object_id END END AS focus_entity,
 CASE WHEN $8='context' AND cosine>=0.32 THEN
   (SELECT count(*) FROM unnest($18::text[]) t(term) WHERE strpos(concat_ws(' ',subject,object,predicate,body),term)>0)>=2
 ELSE false END AS near_text
 FROM eligible e CROSS JOIN focus_choice fc
 LEFT JOIN entity_matches a ON a.entity=e.subject_id LEFT JOIN entity_matches b ON b.entity=e.object_id
 LEFT JOIN unnest($16::bigint[],$17::float8[]) s(version_id,similarity) ON s.version_id=e.id
 WHERE $8='' OR ($2='' OR NOT (coalesce(a.blocked,false) OR coalesce(b.blocked,false)))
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
 WHEN $8<>'' AND length(predicate)>=3 AND (CASE WHEN $20<>'' OR $23<>'' THEN focus_predicate ELSE predicate_match END) THEN 'relation'
 WHEN title_operation THEN 'operation'
 END AS route
 FROM signals
 ), unique_hits AS (
 SELECT *,row_number() OVER(PARTITION BY CASE WHEN $8='' THEN id END,subject_id,relation_key,object_id,body,category,applies,scope
 ORDER BY CASE route WHEN 'entity' THEN 4 WHEN 'alias' THEN 3 WHEN 'text' THEN 2 ELSE 0 END DESC, id DESC) AS copy_no
 FROM scored CROSS JOIN focused_context fc
 WHERE route IS NOT NULL
 AND (NOT fc.has_identity OR focus_entity IS NOT NULL OR
      (entity_match IS NULL AND alias_match IS NULL AND (focus_predicate OR title_operation OR similarity IS NOT NULL)))
 ), prioritized AS MATERIALIZED (
 SELECT *,row_number() OVER(PARTITION BY focus_entity ORDER BY
   focus_predicate::int DESC,coalesce(cardinality(focus_hints),0) DESC,
   CASE WHEN cardinality(focus_hints)>0 AND category='convention' THEN 2
        WHEN cardinality(focus_hints)>0 AND category='fact' THEN 1 ELSE 0 END DESC,
   CASE route WHEN 'entity' THEN 4 WHEN 'alias' THEN 3 WHEN 'relation' THEN 2 ELSE 0 END DESC,
   role_match DESC,coalesce(focus_cosine,0) DESC,id DESC) AS focus_position
 FROM unique_hits WHERE copy_no=1
 ), ranked AS MATERIALIZED (
 SELECT *,jsonb_strip_nulls(jsonb_build_object('kind',route,
 'hints',CASE WHEN cardinality(hints)>0 THEN hints END,
 'focus_match',CASE WHEN focus_entity IS NOT NULL THEN true END,
 'focus_hints',CASE WHEN cardinality(focus_hints)>0 THEN focus_hints END,
 'role_match',nullif(role_match,false),'predicate_match',nullif(predicate_match,false),
 'label',CASE route WHEN 'entity' THEN entity_match WHEN 'alias' THEN alias_match END,
 'semantic',round(similarity::numeric,4),
 'character',CASE WHEN route='character' OR (route='graph' AND near_text) THEN round(cosine::numeric,4) END)) AS reason,
 row_number() OVER(ORDER BY
 (focus_entity IS NOT NULL) DESC,
 CASE WHEN focus_entity IS NOT NULL THEN focus_position END ASC NULLS LAST,
 CASE WHEN ($20<>'' OR $23<>'') AND focus_predicate THEN 1 ELSE 0 END DESC,
 title_operation DESC,
 CASE WHEN ($20<>'' OR $23<>'') THEN coalesce(cardinality(focus_hints),0) ELSE 0 END DESC,
 CASE route WHEN 'entity' THEN 4 WHEN 'alias' THEN 3 WHEN 'relation' THEN 2 WHEN 'text' THEN 2 ELSE 0 END DESC,
 (least(coalesce(cardinality(hints),0),3)*0.15+predicate_match::int*0.18+role_match::int*0.08+
 coalesce(similarity,0)*0.8+coalesce(cosine,0)*0.2) DESC,id DESC) AS position
 FROM prioritized
 ), hits AS MATERIALIZED (
 SELECT * FROM ranked WHERE $4::bigint=0 OR position>(SELECT position FROM ranked WHERE id=$4)
 ORDER BY position LIMIT $12
 ), receipts AS (
 INSERT INTO public.knowledge_uses(project_id,version_id,exploration_id,conversation_id,role,channel,reason,revision,attempt_id)
 SELECT $1,id,NULLIF($13::bigint,0),NULLIF($14::bigint,0),$15,$8,reason,NULLIF($26::bigint,0),NULLIF($27::bigint,0) FROM hits WHERE $8 IN ('context','search')
 )
 SELECT coalesce(json_agg((to_jsonb(h)
 - CASE WHEN $8='' THEN ARRAY[]::text[] ELSE ARRAY['aliases','object_aliases','distinct_names','object_distinct_names','sources','merged_into'] END
 - ARRAY['hints','features','has_identity','focus_entity','focus_position','focus_predicate','title_operation','focus_hints','focus_cosine','role_match','predicate_match','copy_no','relation_key','lexical','cosine','position','route','entity_match','alias_match','similarity','near_text']) ||
 CASE WHEN $8='reference' THEN jsonb_build_object('body',left(body,240),'evidence',NULL)
 WHEN $11='summary' THEN jsonb_build_object('body',left(body,140),'evidence',NULL,'truncated',length(body)>140)
 WHEN $8='context' THEN jsonb_build_object('body',left(body,480),'evidence',left(evidence,180),'truncated',length(body)>480 OR length(evidence)>180)
 ELSE '{}'::jsonb END ORDER BY position),'[]') FROM hits h`

func (s *AegissStore) KnowledgeUses(ctx context.Context, p, id, before int64) (json.RawMessage, error) {
	var out json.RawMessage
	err := s.pool.QueryRowContext(ctx, `SELECT coalesce(json_agg(x),'[]') FROM (
 SELECT id,version_id,exploration_id,conversation_id,role,channel,created_at,reason,revision,attempt_id FROM public.knowledge_uses
 WHERE project_id=$1 AND version_id=$2 AND ($3::bigint=0 OR id<$3) ORDER BY id DESC LIMIT 50) x`, p, id, before).Scan(&out)
	return out, err
}
