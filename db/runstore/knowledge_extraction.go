package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// One durable work item per task. Only an explicit request can retry a final failure.
// Replaying unchanged input reuses the completion fingerprint, including a zero result.
func enqueueExtraction(ctx context.Context, tx *sql.Tx, project, task int64, automatic bool) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO public.knowledge_extractions AS j(task,project_id,revision,automatic,state)
 SELECT e.id,e.project_id,e.revision,$3,'queued' FROM public.explorations e
 WHERE e.id=$2 AND ($1::bigint=0 OR e.project_id=$1) AND e.status IN ('achieved','failed','cancelled')
 AND (NOT $3 OR EXISTS(SELECT FROM public.knowledge_settings k WHERE k.project_id=e.project_id AND k.recall AND k.extract FOR SHARE))
 ON CONFLICT(task) DO UPDATE SET state='queued',revision=excluded.revision,automatic=excluded.automatic,
 attempts=0,added=0,lease=j.lease+1,available_at=now()
 WHERE $3 OR j.revision<>excluded.revision OR j.state NOT IN ('queued','running')`, project, task, automatic)
	if err != nil || automatic {
		return err
	}
	n, err := res.RowsAffected()
	if n == 0 && err == nil {
		return ErrAegissStale
	}
	return err
}

func (s *AegissStore) QueueExtraction(ctx context.Context, p, task int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var finished bool
	if err = tx.QueryRowContext(ctx, `SELECT status IN ('achieved','failed','cancelled') FROM public.explorations WHERE project_id=$1 AND id=$2 FOR SHARE`, p, task).Scan(&finished); err != nil {
		return err
	}
	if !finished {
		return ErrKnowledge
	}
	settings, err := lockKnowledgeSettings(ctx, tx, p)
	if err != nil {
		return err
	}
	if !settings.Recall {
		return ErrMemoryDisabled
	}
	if err = enqueueExtraction(ctx, tx, p, task, false); err != nil {
		return err
	}
	return tx.Commit()
}

type ExtractionStatus struct {
	State  string `json:"state"`
	Added  int    `json:"added"`
	Legacy int    `json:"legacy"`
}

const legacyCopies = ` FROM public.knowledge_versions v JOIN public.exploration_nodes n ON n.id=v.source_node AND n.exploration_id=v.source_task
 WHERE v.project_id=$1 AND v.source_task=$2 AND v.state='pending' AND v.prior IS NULL AND v.extraction_sources IS NULL
 AND v.body=left(n.payload->>'summary',1600) AND v.evidence=left(n.payload->>'evidence',800)`

func (s *AegissStore) ExtractionStatus(ctx context.Context, p, task int64) (out ExtractionStatus, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT coalesce(j.state,'idle'),coalesce(j.added,0),(SELECT count(*)`+legacyCopies+`)
 FROM public.explorations e LEFT JOIN public.knowledge_extractions j ON j.task=e.id AND j.revision=e.revision
 WHERE e.project_id=$1 AND e.id=$2`, p, task).Scan(&out.State, &out.Added, &out.Legacy)
	return
}

// Only archive untouched legacy copies after the operator compares the new pending drafts.
func (s *AegissStore) ArchiveLegacyCopies(ctx context.Context, p, task int64) (int64, error) {
	res, err := s.pool.ExecContext(ctx, `UPDATE public.knowledge_versions SET state='superseded',decided_at=now()
 WHERE state='pending' AND id IN (SELECT v.id`+legacyCopies+`)
 AND EXISTS(SELECT FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 JOIN public.explorations e ON e.id=k.source_task
 WHERE k.project_id=$1 AND k.source_task=$2 AND k.status IN ('pending','active')
 AND (v.extraction_sources->0->>'revision')::bigint=e.revision)`, p, task)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type ExtractionJob struct {
	Project, Task, Revision, Lease int64
	Status, Locale, Fingerprint    string
}

func (s *AegissStore) ClaimExtraction(ctx context.Context, timeout time.Duration) (*ExtractionJob, error) {
	var j ExtractionJob
	err := s.pool.QueryRowContext(ctx, `WITH ready AS (
 SELECT j.task,e.status,e.output_locale FROM public.knowledge_extractions j
 JOIN public.explorations e ON e.id=j.task AND e.project_id=j.project_id AND e.revision=j.revision
 LEFT JOIN public.knowledge_settings k ON k.project_id=j.project_id
 WHERE j.state IN ('queued','running') AND j.available_at<=now() AND e.status IN ('achieved','failed','cancelled')
 AND coalesce(k.recall,true) AND (NOT j.automatic OR k.extract)
 ORDER BY j.available_at,j.task LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
 UPDATE public.knowledge_extractions j SET state='running',attempts=attempts+1,lease=lease+1,
 available_at=now()+$1*interval '1 second' FROM ready r WHERE j.task=r.task
 RETURNING j.project_id,j.task,j.revision,j.lease,r.status,r.output_locale,j.fingerprint`, timeout.Seconds()+30).Scan(&j.Project, &j.Task, &j.Revision, &j.Lease, &j.Status, &j.Locale, &j.Fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &j, err
}
func (s *AegissStore) FailExtraction(ctx context.Context, j *ExtractionJob) error {
	_, err := s.pool.ExecContext(ctx, `UPDATE public.knowledge_extractions SET state=CASE WHEN attempts>=3 THEN 'failed' ELSE 'queued' END,
 available_at=now()+attempts*interval '30 seconds' WHERE task=$1 AND lease=$2 AND state='running'`, j.Task, j.Lease)
	return err
}

type ExtractionSource struct {
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	Revision int64  `json:"revision"`
	Digest   string `json:"digest,omitempty"`
	Section  string `json:"section,omitempty"`
}
type ExtractionMaterial struct {
	Key               string           `json:"key"`
	Kind              string           `json:"kind"`
	Text              string           `json:"text"`
	ObservationStatus string           `json:"observation_status,omitempty"`
	Source            ExtractionSource `json:"-"`
}

// References are comparison context, never eligible evidence for a new claim.
type ExtractionReference struct {
	ID            int64          `json:"id"`
	Status        string         `json:"status"`
	Kind          string         `json:"kind"`
	Subject       string         `json:"subject"`
	Predicate     string         `json:"predicate"`
	Category      string         `json:"category"`
	Object        string         `json:"object,omitempty"`
	Body          string         `json:"body"`
	Applies       string         `json:"applies,omitempty"`
	Scope         KnowledgeScope `json:"scope"`
	Aliases       []string       `json:"aliases,omitempty"`
	DistinctNames []string       `json:"distinct_names,omitempty"`
	Truncated     bool           `json:"truncated,omitempty"`
}

type ExtractionInput struct {
	Locale     string                `json:"locale"`
	Outcome    string                `json:"outcome"`
	Materials  []ExtractionMaterial  `json:"materials"`
	References []ExtractionReference `json:"existing_memories,omitempty"`
}
type ExtractionProposal struct {
	Form KnowledgeForm `json:"form"`
	Keys []string      `json:"sources"`
}

func excerpt(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// Keep source identities host-side. Never load messages, prompts, tool output or arbitrary files.
func (s *AegissStore) ExtractionInput(ctx context.Context, j *ExtractionJob, clean func(string) string) (ExtractionInput, error) {
	in, err := s.extractionMaterials(ctx, j, clean)
	if err != nil || len(in.Materials) == 0 {
		return in, err
	}
	in.References, err = s.extractionReferences(ctx, j, in.Materials, clean)
	return in, err
}

func (s *AegissStore) extractionMaterials(ctx context.Context, j *ExtractionJob, clean func(string) string) (ExtractionInput, error) {
	in := ExtractionInput{Locale: j.Locale, Outcome: j.Status}
	add := func(kind, text string, src ExtractionSource) {
		if clean != nil {
			text = clean(text)
		}
		if strings.TrimSpace(text) == "" {
			return
		}
		src.Revision = j.Revision
		src.Kind = kind
		in.Materials = append(in.Materials, ExtractionMaterial{Key: fmt.Sprintf("E%d", len(in.Materials)+1), Kind: kind, Text: text, Source: src})
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT n.id,coalesce(n.payload->>'confidence',''),left(n.payload->>'summary',1200),
 left(n.payload->>'evidence',500),coalesce(n.payload->>'delivery',''),coalesce(n.payload->>'delivery_sha256',''),
 (SELECT d.content FROM public.exploration_deliveries d WHERE d.exploration_id=e.id AND d.revision=e.revision AND d.fact_id=n.id
 AND d.digest=n.payload->>'delivery_sha256' AND d.name=n.payload->>'delivery' AND octet_length(d.content)<=65536 LIMIT 1),
 EXISTS(SELECT FROM public.execution_receipts r WHERE r.exploration_id=e.id AND r.revision=e.revision AND r.attempt_id=n.attempt_id
 AND r.tool IN ('Write','Edit','MultiEdit') AND r.state='ok' AND r.target=n.payload->>'delivery' AND r.digest=n.payload->>'delivery_sha256'),
 NOT EXISTS(SELECT FROM public.domain_artifacts a WHERE a.project_id=e.project_id AND a.source_task=e.id AND a.digest=n.payload->>'delivery_sha256' AND a.withdrawn_at IS NOT NULL)
 FROM public.explorations e JOIN public.exploration_nodes n ON n.exploration_id=e.id AND n.revision=e.revision
 WHERE e.project_id=$1 AND e.id=$2 AND e.revision=$3 AND e.status=$4 AND n.kind='fact' AND n.state='confirmed'
 AND coalesce(n.payload->>'confidence','') IN ('observed','','inferred') AND coalesce(n.payload->>'review_of','0')='0'
 AND btrim(n.payload->>'summary')<>'' AND btrim(n.payload->>'evidence')<>''
 AND (n.attempt_id=0 OR EXISTS(SELECT FROM public.exploration_attempts a WHERE a.id=n.attempt_id AND a.exploration_id=e.id AND a.state='done'))
 AND NOT EXISTS(SELECT FROM public.knowledge_versions k WHERE k.project_id=e.project_id AND k.source_node=n.id AND k.state='rejected')
 ORDER BY (n.payload ? 'delivery') DESC,n.id DESC LIMIT 256`, j.Project, j.Task, j.Revision, j.Status)
	if err != nil {
		return in, err
	}
	defer rows.Close()
	facts, reports := 12000, 18000
	for rows.Next() {
		var id int64
		var confidence, summary, evidence, name, digest string
		var allowed, receipt bool
		var sealed []byte
		if err = rows.Scan(&id, &confidence, &summary, &evidence, &name, &digest, &sealed, &receipt, &allowed); err != nil {
			return in, err
		}
		if confidence != "inferred" && name != "" && allowed && reports > 0 && digest != "" && j.Status == "achieved" {
			if len(sealed) == 0 && receipt {
				if r, e := readReport(ctx, j.Task, name); e == nil {
					sealed = []byte(r.Content)
				}
			}
			if reportName(name) && len(sealed) > 0 && researchDigest(sealed) == digest && utf8.Valid(sealed) {
				if clean != nil {
					name = clean(name)
				}
				text := excerpt(string(sealed), min(reports, 12500))
				reports -= len([]rune(text))
				add("report", text, ExtractionSource{ID: id, Digest: digest, Section: name})
			}
		}
		if facts <= 0 || (name != "" && confidence != "inferred") {
			continue
		}
		kind := "fact"
		if confidence == "inferred" {
			kind = "inferred"
		}
		text := excerpt(summary+" — "+evidence, min(650, facts))
		facts -= len([]rune(text))
		add(kind, text, ExtractionSource{ID: id})
	}
	if err = rows.Err(); err != nil {
		return in, err
	}
	if j.Status != "achieved" {
		return in, nil
	}
	var id int64
	var raw []byte
	var digest string
	err = s.pool.QueryRowContext(ctx, `SELECT v.id,v.data,v.digest FROM public.research_versions v JOIN public.research_periods p ON p.id=v.period_id AND p.exploration_id=v.exploration_id AND p.project_id=v.project_id
 WHERE v.project_id=$1 AND v.exploration_id=$2 AND v.revision=$3 AND v.status IN ('validated','accepted','confirmed') AND v.withdrawn_at IS NULL ORDER BY v.id DESC LIMIT 1`, j.Project, j.Task, j.Revision).Scan(&id, &raw, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return in, nil
	}
	if err != nil {
		return in, err
	}
	var snap ResearchSnapshot
	if err = json.Unmarshal(raw, &snap); err != nil {
		return in, err
	}
	remaining := 10000
	for _, p := range snap.Products {
		for _, m := range p.Metrics {
			label := p.Name + " / " + m.Name
			parts := []string{label, m.Source.URL, m.Unit, m.CompareBasis, m.Conditions}
			if m.Status != "verified" && m.Status != "zero" {
				parts = append(parts, m.Reason, m.Source.Error)
			}
			text := excerpt(strings.Join(parts, " · "), min(remaining, 900))
			if clean != nil {
				label = clean(label)
			}
			before := len(in.Materials)
			add("research", text, ExtractionSource{ID: id, Digest: digest, Section: excerpt(label, 160)})
			if len(in.Materials) > before {
				in.Materials[before].ObservationStatus = m.Status
			}
			remaining -= len([]rune(text))
			if remaining <= 0 {
				return in, nil
			}
		}
	}
	return in, nil
}

func (s *AegissStore) extractionReferences(ctx context.Context, j *ExtractionJob, materials []ExtractionMaterial, clean func(string) string) ([]ExtractionReference, error) {
	var texts []string
	for _, m := range materials {
		texts = append(texts, m.Text)
	}
	var raw []byte
	err := s.pool.QueryRowContext(ctx, `WITH memories AS (
 SELECT k.id,k.status,k.source_task,k.category,k.body,k.applies,
 coalesce(k.subject,v.extraction_draft->>'subject','') AS subject,
 coalesce(k.kind,v.extraction_draft->>'kind','') AS kind,
 coalesce(nullif(k.predicate,''),v.extraction_draft->>'predicate','') AS predicate,
 coalesce(k.object,v.extraction_draft->>'object','') AS object,
 coalesce(v.extraction_draft->'scope',k.scope) AS scope,
 coalesce(v.extraction_draft->'aliases',to_jsonb(v.aliases)) AS aliases,
 coalesce(v.extraction_draft->'distinct_names',to_jsonb(v.distinct_names)) AS distinct_names,
 EXISTS(SELECT FROM public.knowledge_uses u WHERE u.project_id=$1 AND u.exploration_id=$2 AND u.version_id=k.id) AS recalled
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 WHERE k.project_id=$1 AND k.status IN ('active','pending'))
 SELECT coalesce(jsonb_agg(to_jsonb(m)-'source_task'-'recalled'),'[]') FROM (
 SELECT id,status,kind,subject,predicate,category,object,left(body,480) AS body,length(body)>480 AS truncated,applies,scope,aliases,distinct_names,source_task,recalled
 FROM memories WHERE subject<>'' AND (recalled OR source_task=$2 OR public.knowledge_mentions($3,subject)
 OR EXISTS(SELECT FROM jsonb_array_elements_text(coalesce(nullif(aliases,'null'::jsonb),'[]'::jsonb)) a WHERE public.knowledge_mentions($3,a)))
 ORDER BY recalled DESC,(status='active') DESC,id DESC LIMIT 48) m`, j.Project, j.Task, strings.Join(texts, "\n")).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var refs []ExtractionReference
	if err = json.Unmarshal(raw, &refs); err != nil {
		return nil, err
	}
	if clean != nil {
		for i := range refs {
			r := &refs[i]
			for _, field := range []*string{&r.Kind, &r.Subject, &r.Predicate, &r.Category, &r.Object, &r.Body, &r.Applies} {
				*field = clean(*field)
			}
			for _, list := range [][]string{r.Aliases, r.DistinctNames, r.Scope.TaskTypes, r.Scope.Scenarios, r.Scope.Operations, r.Scope.RequireAll, r.Scope.RequireAny, r.Scope.Exclude} {
				for k := range list {
					list[k] = clean(list[k])
				}
			}
		}
	}
	return refs, nil
}

func (in ExtractionInput) Fingerprint() string {
	refs := make([]ExtractionSource, 0, len(in.Materials))
	for _, m := range in.Materials {
		refs = append(refs, m.Source)
	}
	// Comparison context can change after an approval. Replaying unchanged
	// task evidence is still the same job; it should not create fresh duplicates.
	return requestDigest([]any{"domain-memory-v6", in.Locale, in.Outcome, in.Materials, refs})
}

// Reject workflow metadata even if a provider ignores the extraction instructions.
var extractionNoise = regexp.MustCompile(`(?i)/workspace/|(?:fact|intent|receipt|回执)\s*#?\s*\d+|(?:version|fact|intent|receipt|series|attempt)_id\s*[:=]|\b[pms]\d+\b|(?:口径|价格|主值|记为|计为|数量)为?\s*\d+|开源(?:产品|软件)(?:本体)?(?:免费|不收|无需付费)|已交付|验收通过|独立复核通过|\bverified\b|\bv\d+\.\d+\.\d+\b|\d+(?:\.\d+)?\s*(?:USD|CNY|EUR|美元|元/月|个版本|次更新|条更新)|(?:USD|CNY|[$¥])\s*\d+|\d{4}-\d\d-\d\d|\bnot_applicable\b`)

// Activity in one window is not evidence for a standing rule to switch
// the primary measurement channel. Such exceptions require manual review.
var unsourcedSwitch = regexp.MustCompile(`(?i)(?:不活跃|长期无|长期不更新|活跃时|不更新时|无新增时|inactive|no new releases).{0,48}(?:主值|为准|沿用|切换|改用|口径|instead|primary)`)

// A task-local label immediately followed by its expanded name is redundant.
// Only keep the expansion. A bare label still fails the noise check below.
var expandedLabel = regexp.MustCompile(`\b[pms][0-9]+\s*[（(]([^()（）\n]{3,96})[）)]`)

// Missing evidence cannot establish a count of zero or a free price. These
// guards reject common unqualified defaults even when the model misses the
// review instruction. Explicit warnings against such defaults remain valid.
var missingZeroRules = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:缺失|缺少|缺一项|缺项|缺测|未核实|未验证|未披露|未公开|无法核实|无法获取|不可达|无法访问|未获取|无数据|没有数据|无证据|没有证据|空值|不适用|未知).{0,28}?(按|以|用|视为|当作|算作|记(?:为)?|计(?:为)?|填(?:为|入)?|置为|默认为|默认|等于|归为|为|=|→)\s*(?:0(?:\b|次|条|元|个)|零|免费)`),
	regexp.MustCompile(`(?i)\b(?:missing|unverified|inaccessible|unavailable|unknown|null|not disclosed|undisclosed|not applicable|no data|no evidence)\b.{0,48}?(\b(?:as|to|is|are|be|means|equals?|default(?:s)?(?: to)?)\b|=|->)\s*(?:0\b|zero\b|free\b)`),
}
var zeroDefaultNegation = regexp.MustCompile(`(?i)(?:(?:不得|不应(?:当)?|不能|不可|不要|禁止|避免|不允许|不)(?:直接|一律|自动|默认|将其|把它|将|把)?|\b(?:never|do not|don\x27t|must not|should not|cannot|not)(?:\s+(?:treat|count|impute|fill|assume|replace|default|regard|consider))?)\s*$`)
var gapTerms = regexp.MustCompile(`(?i)缺失|缺口|未披露|未公开|未核实|未验证|不可达|无法|不适用|missing|unverified|inaccessible|unavailable|unknown|not applicable|undisclosed`)

func missingDefaultsToZero(body string) bool {
	for _, clause := range strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune("。；;\n!！?？", r) }) {
		for _, pattern := range missingZeroRules {
			for _, match := range pattern.FindAllStringSubmatchIndex(clause, -1) {
				// The negation must qualify the missing value or the conversion,
				// not an unrelated instruction earlier in the same sentence.
				if !zeroDefaultNegation.MatchString(clause[:match[0]]) && !zeroDefaultNegation.MatchString(clause[match[0]:match[2]]) {
					return true
				}
			}
		}
	}
	return false
}

func referenceMatchesSubject(r ExtractionReference, f KnowledgeForm) bool {
	if strings.EqualFold(r.Subject, f.Subject) {
		return true
	}
	return slices.ContainsFunc(r.Aliases, func(a string) bool { return strings.EqualFold(a, f.Subject) }) ||
		slices.ContainsFunc(f.Aliases, func(a string) bool { return strings.EqualFold(a, r.Subject) })
}

func (in ExtractionInput) NeedsRefinement(proposals []ExtractionProposal) bool {
	for _, p := range proposals {
		if extractionNoise.MatchString(p.Form.Body) || unsourcedSwitch.MatchString(p.Form.Body) || missingDefaultsToZero(p.Form.Body) || len([]rune(p.Form.Body)) > 140 ||
			slices.ContainsFunc(in.References, func(r ExtractionReference) bool { return referenceMatchesSubject(r, p.Form) }) {
			return true
		}
	}
	return false
}

func (in ExtractionInput) prepare(proposal ExtractionProposal, clean func(string) string) (KnowledgeForm, []ExtractionSource, error) {
	f := proposal.Form
	if slices.ContainsFunc(in.Materials, func(m ExtractionMaterial) bool { return m.Kind == "research" }) {
		f.Body = expandedLabel.ReplaceAllString(f.Body, "$1")
	}
	if len(f.Scope.RequireAll)+len(f.Scope.RequireAny)+len(f.Scope.Exclude) > 0 || f.Applies != "" || f.StartsAt != nil || f.ExpiresAt != nil || f.SourceTask != 0 || f.Artifact != 0 || len(proposal.Keys) == 0 || len(proposal.Keys) > 8 {
		return f, nil, ErrKnowledge
	}
	var sources []ExtractionSource
	var texts []string
	observed, inferred, gap := false, false, false
	for _, key := range proposal.Keys {
		i := slices.IndexFunc(in.Materials, func(m ExtractionMaterial) bool { return m.Key == key })
		if i < 0 {
			return f, nil, ErrKnowledge
		}
		m := in.Materials[i]
		if slices.Contains(sources, m.Source) {
			continue
		}
		if m.Kind == "inferred" {
			inferred = true
		} else if m.Kind == "research" && m.ObservationStatus != "" && m.ObservationStatus != "verified" && m.ObservationStatus != "zero" {
			gap = true
		} else {
			observed = true
		}
		sources = append(sources, m.Source)
		texts = append(texts, m.Text)
	}
	gapLesson := gap && gapTerms.MatchString(f.Body) && (f.Category == "lesson" || f.Category == "warning" || f.Category == "convention")
	if !observed && !gapLesson || inferred && f.Category != "warning" || in.Outcome != "achieved" && f.Category != "warning" && f.Category != "lesson" {
		return f, nil, ErrKnowledge
	}
	if f.Kind == "" {
		f.Kind = "concept"
	}
	if err := f.Normalize(clean); err != nil {
		return f, nil, err
	}
	switch f.Category {
	case "fact", "lesson", "warning", "convention", "decision":
	default:
		return f, nil, ErrKnowledge
	}
	// The pending list and summary may display the body without its graph title.
	if !strings.Contains(strings.ToLower(f.Body), strings.ToLower(f.Subject)) {
		f.Body = f.Subject + " · " + f.Body
	}
	// Identity hints are optional. Only use names that occur literally in cited material.
	for _, field := range []*[]string{&f.Aliases, &f.ObjectAliases, &f.DistinctNames, &f.ObjectDistinctNames} {
		*field = slices.DeleteFunc(slices.Clone(*field), func(name string) bool {
			return !slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(strings.ToLower(t), strings.ToLower(name)) })
		})
	}
	if len([]rune(f.Body)) > 480 || unsourcedSwitch.MatchString(f.Body) || missingDefaultsToZero(f.Body) || extractionNoise.MatchString(strings.Join([]string{f.Subject, f.Predicate, f.Object, f.Body, strings.Join(f.Scope.Operations, " "), strings.Join(f.Aliases, " ")}, " ")) {
		return f, nil, ErrKnowledge
	}
	// The final quote is always literal. Models occasionally join two real
	// fragments with punctuation that does not occur in the original.
	f.Evidence = literalEvidence(f.Evidence, texts)
	if f.Evidence == "" {
		return f, nil, ErrKnowledge
	}
	return f, sources, nil
}

func literalEvidence(quote string, texts []string) string {
	r := []rune(quote)
	if len(r) < 4 || len(r) > 120 {
		return ""
	}
	for _, t := range texts {
		if strings.Contains(t, quote) {
			return quote
		}
	}
	// Find the longest supported phrase using a monotone search over lengths.
	// Never accept a short accidental match, a local id or a numeric fragment.
	best := ""
	for lo, hi := max(6, len(r)/3), len(r)-1; lo <= hi; {
		size := (lo + hi) / 2
		match := ""
		for i := 0; i+size <= len(r); i++ {
			part := string(r[i : i+size])
			if slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(t, part) }) {
				match = part
				break
			}
		}
		if match == "" {
			hi = size - 1
			continue
		}
		best = match
		lo = size + 1
	}
	best = strings.Trim(best, " ，。；、（）：,;:()|*")
	letters := 0
	for _, c := range best {
		if unicode.IsLetter(c) {
			letters++
		}
	}
	if letters < 6 || extractionNoise.MatchString(best) {
		return ""
	}
	return best
}

// Commit the full batch atomically, after rechecking switches, task, lease and provenance.
// No model call or workspace read holds a lock on the task.
func (s *AegissStore) CompleteExtraction(ctx context.Context, j *ExtractionJob, in ExtractionInput, proposals []ExtractionProposal, clean func(string) string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize the final duplicate check with approvals and other extraction
	// completions for this project. Model calls happen before this transaction.
	var project int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, j.Project).Scan(&project); err != nil {
		return err
	}
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT true FROM public.explorations e JOIN public.knowledge_extractions j ON j.task=e.id AND e.revision=j.revision
 LEFT JOIN public.knowledge_settings k ON k.project_id=e.project_id
 WHERE e.project_id=$1 AND e.id=$2 AND e.revision=$3 AND e.status=$4 AND j.lease=$5 AND j.state='running'
 AND coalesce(k.recall,true) AND (NOT j.automatic OR k.extract) FOR SHARE OF e FOR UPDATE OF j`, j.Project, j.Task, j.Revision, j.Status, j.Lease).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	added, valid := 0, 0
	for _, proposal := range proposals {
		f, refs, err := in.prepare(proposal, clean)
		if err != nil {
			continue
		}
		if err = alignKnowledge(ctx, tx, j.Project, &f); err != nil {
			return err
		}
		raw, _ := json.Marshal(refs)
		draft, _ := json.Marshal(f)
		if err = tx.QueryRowContext(ctx, `SELECT public.knowledge_sources_valid($1,$2,$3::jsonb)`, j.Project, j.Task, raw).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrAegissStale
		}
		valid++
		// A changed input must not revive an earlier rejected claim. Distinct relations
		// may share sources, and a single memory may have several supporting facts.
		res, err := tx.ExecContext(ctx, `INSERT INTO public.knowledge_versions(project_id,source_task,category,body,evidence,state,extraction_sources,extraction_draft)
 SELECT $1,$2,$3,$4,$5,'pending',$6,$7::jsonb
 WHERE NOT EXISTS(SELECT FROM public.knowledge_versions v WHERE v.project_id=$1 AND v.source_task=$2
 AND (v.state<>'superseded' OR v.merged_into IS NOT NULL OR EXISTS(SELECT FROM public.knowledge_versions successor WHERE successor.prior=v.id))
 AND ((lower(btrim(v.body))=lower(btrim($4)))
 OR (v.extraction_draft IS NOT NULL
 AND lower(v.extraction_draft->>'subject')=lower($7::jsonb->>'subject')
 AND public.knowledge_key('relation',v.extraction_draft->>'predicate')=public.knowledge_key('relation',$7::jsonb->>'predicate')
 AND (v.state='rejected' OR v.extraction_sources=$6::jsonb))))
 AND NOT EXISTS(SELECT FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id
 WHERE k.project_id=$1 AND k.status IN ('active','pending') AND k.category=$3
 AND lower(coalesce(k.subject,v.extraction_draft->>'subject',''))=lower($7::jsonb->>'subject')
 AND public.knowledge_key('kind',coalesce(k.kind,v.extraction_draft->>'kind',''))=public.knowledge_key('kind',$7::jsonb->>'kind')
 AND public.knowledge_key('relation',coalesce(nullif(k.predicate,''),v.extraction_draft->>'predicate',''))=public.knowledge_key('relation',$7::jsonb->>'predicate')
 AND lower(coalesce(k.object,v.extraction_draft->>'object',''))=lower($7::jsonb->>'object')
 AND public.knowledge_key('kind',coalesce(k.object_kind,v.extraction_draft->>'object_kind',''))=public.knowledge_key('kind',$7::jsonb->>'object_kind')
 AND coalesce(v.extraction_draft->>'applies',k.applies,'')=coalesce($7::jsonb->>'applies','')
 AND coalesce(v.extraction_draft->'scope',k.scope)-ARRAY['task_types','scenarios','operations']=($7::jsonb->'scope')-ARRAY['task_types','scenarios','operations']
 AND k.starts_at IS NULL AND k.expires_at IS NULL
 AND lower(btrim(regexp_replace(k.body,'[[:space:]]+',' ','g')))=lower(btrim(regexp_replace($4,'[[:space:]]+',' ','g'))))`, j.Project, j.Task, f.Category, f.Body, f.Evidence, raw, draft)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		added += int(n)
	}
	if len(proposals) > 0 && valid == 0 {
		return ErrKnowledge
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.knowledge_extractions SET state='done',fingerprint=$2,added=$3 WHERE task=$1`, j.Task, in.Fingerprint(), added)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) ExtractionDraft(ctx context.Context, p, id int64) (*KnowledgeForm, error) {
	var raw []byte
	err := s.pool.QueryRowContext(ctx, `SELECT extraction_draft FROM public.knowledge_versions WHERE project_id=$1 AND id=$2 AND state='pending' AND public.knowledge_sources_valid(project_id,source_task,extraction_sources)`, p, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAegissStale
	}
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var f KnowledgeForm
	err = json.Unmarshal(raw, &f)
	return &f, err
}
