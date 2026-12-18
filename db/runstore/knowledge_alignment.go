package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// The first three lists are ranking hints. Only the last three constrain use.
type KnowledgeScope struct {
	TaskTypes  []string `json:"task_types,omitempty"`
	Scenarios  []string `json:"scenarios,omitempty"`
	Operations []string `json:"operations,omitempty"`
	RequireAll []string `json:"require_all,omitempty"`
	RequireAny []string `json:"require_any,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
}

func (s *KnowledgeScope) Normalize(clean func(string) string) error {
	for _, group := range []*[]string{&s.TaskTypes, &s.Scenarios, &s.Operations, &s.RequireAll, &s.RequireAny, &s.Exclude} {
		values, err := normalizeKnowledgeTerms(*group, "", clean)
		if err != nil {
			return err
		}
		for i, v := range values {
			values[i] = strings.ToLower(v)
		}
		slices.Sort(values)
		*group = values
	}
	for _, v := range s.RequireAll {
		if slices.Contains(s.Exclude, v) {
			return ErrKnowledge
		}
	}
	if len(s.RequireAny) > 0 {
		for _, v := range s.RequireAny {
			if !slices.Contains(s.Exclude, v) {
				return nil
			}
		}
		return ErrKnowledge
	}
	return nil
}

// These equivalences only boost ranking. Never expand a required keyword,
// exclusion or entity name using an inferred task type.
var taskVocabulary = []struct {
	pattern *regexp.Regexp
	labels  string
}{
	{regexp.MustCompile(`分析|统计|\b(analytics|analysis|analy[sz]e|statistics)\b`), "data_analysis 数据分析 分析 统计"},
	{regexp.MustCompile(`报表|报告|周报|月报|\breports?\b`), "report_generation 报告生成 报表 报告"},
	{regexp.MustCompile(`开发|编程|代码|\b(code|coding|development)\b`), "development 开发 编程"},
	{regexp.MustCompile(`排查|诊断|调试|\b(debug|diagnostics|troubleshoot)\b`), "troubleshooting 排查 调试"},
	{regexp.MustCompile(`导出|\bexport\b`), "export 导出"},
	{regexp.MustCompile(`汇总|聚合|统计|\b(aggregate|aggregation)\b`), "aggregate 汇总 聚合 统计"},
	{regexp.MustCompile(`海外|国外|\boverseas\b`), "overseas 海外 国外"},
	{regexp.MustCompile(`国内|\bdomestic\b`), "domestic 国内"},
}

func knowledgeSignals(text string) string {
	text = strings.ToLower(text)
	var tags []string
	for _, v := range taskVocabulary {
		if v.pattern.MatchString(text) {
			tags = append(tags, v.labels)
		}
	}
	return text + " " + strings.Join(tags, " ")
}

type knowledgeLookup interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Prefer the original entity. A reviewed alias is reusable only when unique
// within its type and valid for the same (or unrestricted) conditions.
func alignEntity(ctx context.Context, q knowledgeLookup, p int64, name, kind *string, f KnowledgeForm) error {
	if *name == "" {
		return nil
	}
	if *kind == "" {
		*kind = "concept"
	}
	scope, err := json.Marshal(f.Scope)
	if err != nil {
		return err
	}
	var label, stored string
	err = q.QueryRowContext(ctx, `WITH direct AS (
 SELECT id,label,kind FROM public.knowledge_entities
 WHERE project_id=$1 AND aligned_id IS NULL AND canonical=lower($2) AND public.knowledge_key('kind',kind)=public.knowledge_key('kind',$3)
 ), candidates AS (
 SELECT id,label,kind FROM direct
 UNION
 SELECT e.id,e.label,e.kind FROM public.knowledge_live k
 JOIN public.knowledge_versions v ON v.id=k.id
 CROSS JOIN LATERAL (VALUES (k.subject_id,v.aliases),(k.object_id,v.object_aliases)) a(id,names)
 JOIN public.knowledge_entities e ON e.project_id=k.project_id AND e.id=a.id
 WHERE k.project_id=$1 AND NOT EXISTS(SELECT FROM direct) AND k.status='active'
 AND (k.applies='' OR lower(k.applies)=lower($4))
 AND (k.conditions='{}' OR k.conditions=($5::jsonb-ARRAY['task_types','scenarios','operations']))
 AND public.knowledge_key('kind',e.kind)=public.knowledge_key('kind',$3)
 AND EXISTS (SELECT FROM unnest(a.names) n WHERE lower(n)=lower($2))
 ) SELECT label,kind FROM candidates WHERE (SELECT count(*) FROM candidates)=1`, p, *name, *kind, f.Applies, string(scope)).Scan(&label, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	*name, *kind = label, stored
	return nil
}

func alignKnowledge(ctx context.Context, q knowledgeLookup, p int64, f *KnowledgeForm) error {
	if err := alignEntity(ctx, q, p, &f.Subject, &f.Kind, *f); err != nil {
		return err
	}
	if err := alignEntity(ctx, q, p, &f.Object, &f.ObjectKind, *f); err != nil {
		return err
	}
	// Preserve business wording. Reuse a reviewed spelling for known equivalents.
	err := q.QueryRowContext(ctx, `SELECT predicate FROM public.knowledge_live
 WHERE project_id=$1 AND status='active' AND lower(subject)=lower($2)
 AND public.knowledge_key('kind',kind)=public.knowledge_key('kind',$3)
 AND relation_key=public.knowledge_key('relation',$4) ORDER BY id LIMIT 1`, p, f.Subject, f.Kind, f.Predicate).Scan(&f.Predicate)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return f.Normalize(nil)
}

// Read only a bounded set of applicable references for the memory agent.
// Neither evidence nor raw source, task, conversation or usage data is sent.
type KnowledgeReference struct {
	Subject    string `json:"subject"`
	Kind       string `json:"kind"`
	Predicate  string `json:"predicate"`
	Object     string `json:"object,omitempty"`
	ObjectKind string `json:"object_kind,omitempty"`
	Body       string `json:"body"`
	Alias      string `json:"alias,omitempty"`
}

func (s *AegissStore) KnowledgeReferences(ctx context.Context, p int64, text string, clean func(string) string) ([]KnowledgeReference, error) {
	if clean != nil {
		text = clean(text)
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT k.subject,k.kind,k.predicate,coalesce(k.object,''),coalesce(k.object_kind,''),left(k.body,240),coalesce(a.label,'')
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 LEFT JOIN LATERAL (SELECT n AS label FROM unnest(v.aliases||v.object_aliases) n
 WHERE public.knowledge_mentions($2,n) ORDER BY length(n) DESC LIMIT 1) a ON true
 WHERE k.project_id=$1 AND k.status='active' AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 AND public.knowledge_in_scope($2,k.applies,k.scope)
 AND NOT EXISTS (SELECT FROM public.knowledge_live x WHERE x.project_id=$1 AND x.status='active'
  AND x.subject_id=k.subject_id AND x.relation_key=k.relation_key AND public.knowledge_in_scope($2,x.applies,x.scope)
  AND (x.body,x.object_id) IS DISTINCT FROM (k.body,k.object_id))
 AND (public.knowledge_mentions($2,k.subject) OR public.knowledge_mentions($2,k.object) OR a.label IS NOT NULL
 OR ((SELECT count(*) FROM unnest($3::text[]) t WHERE strpos(k.subject||' '||k.body,t)>0)>=2
 AND (SELECT sum(x*y) FROM unnest(k.features,$4::real[]) d(x,y))>=0.40))
 ORDER BY public.knowledge_mentions($2,k.subject) DESC, (a.label IS NOT NULL) DESC,k.id DESC LIMIT 6`, p, text, knowledgeTerms(text), knowledgeVector(text))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []KnowledgeReference
	for rows.Next() {
		var r KnowledgeReference
		if err = rows.Scan(&r.Subject, &r.Kind, &r.Predicate, &r.Object, &r.ObjectKind, &r.Body, &r.Alias); err != nil {
			return nil, err
		}
		if clean != nil {
			for _, field := range []*string{&r.Subject, &r.Kind, &r.Predicate, &r.Object, &r.ObjectKind, &r.Body, &r.Alias} {
				*field = clean(*field)
			}
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

type KnowledgeAlignment struct {
	Form    KnowledgeForm   `json:"form"`
	Matches json.RawMessage `json:"matches"`
}

func (s *AegissStore) PreviewKnowledge(ctx context.Context, p, prior int64, f KnowledgeForm) (KnowledgeAlignment, error) {
	var out KnowledgeAlignment
	if err := f.Normalize(nil); err != nil {
		return out, err
	}
	if err := alignKnowledge(ctx, s.pool, p, &f); err != nil {
		return out, err
	}
	out.Form = f
	scope, err := json.Marshal(f.Scope)
	if err != nil {
		return out, err
	}
	err = s.pool.QueryRowContext(ctx, `SELECT coalesce(json_agg(m),'[]') FROM (
 SELECT id,subject,kind,predicate,object,object_kind,scope,applies,starts_at,expires_at,left(body,180) AS body,
 CASE WHEN public.knowledge_key('kind',kind)<>public.knowledge_key('kind',$4) OR lower(subject)<>lower($3) THEN 'ambiguous'
 WHEN relation_key<>public.knowledge_key('relation',$5) THEN 'related'
 WHEN (applies<>'' AND $6<>'' AND lower(applies)<>lower($6)) OR conditions<>($7::jsonb-ARRAY['task_types','scenarios','operations']) THEN 'scope'
 WHEN body=$8 AND coalesce(lower(object),'')=lower($9) AND coalesce(public.knowledge_key('kind',object_kind),'')=public.knowledge_key('kind',$10) THEN 'duplicate'
 ELSE 'conflict' END AS result
 FROM public.knowledge_live k JOIN (SELECT id AS vid,aliases FROM public.knowledge_versions WHERE project_id=$1) v ON k.id=v.vid
 WHERE project_id=$1 AND id<>$2 AND status IN ('active','conflict')
 AND (lower(subject)=lower($3) OR EXISTS(SELECT FROM unnest(v.aliases) n WHERE lower(n)=lower($3))
 OR EXISTS(SELECT FROM unnest($11::text[]) n WHERE lower(n)=lower(subject) OR EXISTS(SELECT FROM unnest(v.aliases) m WHERE lower(n)=lower(m))))
 ORDER BY (relation_key=public.knowledge_key('relation',$5)) DESC, id DESC LIMIT 6
 ) m`, p, prior, f.Subject, f.Kind, f.Predicate, f.Applies, string(scope), f.Body, f.Object, f.ObjectKind, f.Aliases).Scan(&out.Matches)
	return out, err
}

// Both the legacy read-only preview and queued quality checks use the same
// pair rules. Only the preview collapses matches to one example per version.
const localFindingsSQL = `WITH live AS MATERIALIZED (
 SELECT k.id,k.subject_id,k.subject,k.kind,k.predicate,k.relation_key,k.object_id,k.body,k.status,
 k.applies,k.conditions,v.aliases
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 WHERE k.project_id=$1 AND k.availability='active' AND ($2::bigint IS NULL OR k.id<=$2)
 ), names AS MATERIALIZED (
 SELECT DISTINCT id,lower(name) AS label FROM live CROSS JOIN LATERAL unnest(aliases||ARRAY[subject]) name
 ), pairs AS (
 SELECT a.id AS hi,b.id AS lo FROM names a JOIN names b ON b.label=a.label AND b.id<a.id
 WHERE a.id>$3 AND ($4::bigint=0 OR a.id=$4 OR b.id=$4) GROUP BY a.id,b.id
 ), findings AS (
 SELECT a.id,a.subject,a.kind,a.predicate,a.status,b.id AS other_id,b.subject AS other_subject,b.kind AS other_kind,
 b.predicate AS other_predicate,left(a.body,160) AS body,left(b.body,160) AS other_body,CASE
 WHEN a.subject_id<>b.subject_id THEN 'ambiguous'
 WHEN a.status='conflict' AND b.status='conflict' AND a.conditions=b.conditions AND (lower(a.applies)=lower(b.applies) OR a.applies='' OR b.applies='') AND (a.body,a.object_id) IS DISTINCT FROM (b.body,b.object_id) THEN 'conflict'
 WHEN (a.body,a.object_id) IS NOT DISTINCT FROM (b.body,b.object_id) AND a.conditions=b.conditions AND lower(a.applies)=lower(b.applies) THEN 'duplicate'
 WHEN a.predicate<>b.predicate OR a.kind<>b.kind THEN 'wording' END AS issue
 FROM pairs p JOIN live a ON a.id=p.hi JOIN live b ON b.id=p.lo
 WHERE a.subject_id<>b.subject_id OR a.relation_key=b.relation_key
 )`

// KnowledgeReviewIssues is a local, read-only scan. A correction always goes
// through normal revision so historical source links and receipts stay intact.
func (s *AegissStore) KnowledgeReviewIssues(ctx context.Context, p, before int64) (json.RawMessage, error) {
	var upper *int64
	if before > 0 {
		limit := before - 1
		upper = &limit
	}
	var raw json.RawMessage
	err := s.pool.QueryRowContext(ctx, localFindingsSQL+`, page AS (
 SELECT DISTINCT ON(id) * FROM findings WHERE issue IS NOT NULL
 ORDER BY id DESC,CASE issue WHEN 'conflict' THEN 0 WHEN 'ambiguous' THEN 1 ELSE 2 END,other_id LIMIT 20
 ) SELECT coalesce(json_agg(page ORDER BY id DESC),'[]') FROM page`, p, upper, 0, 0).Scan(&raw)
	return raw, err
}
