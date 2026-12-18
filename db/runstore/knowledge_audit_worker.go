package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type AuditFact struct {
	Scope     KnowledgeScope `json:"scope"`
	StartsAt  *time.Time     `json:"starts_at"`
	ID        int64          `json:"id"`
	Subject   string         `json:"subject"`
	Predicate string         `json:"predicate"`
	Object    string         `json:"object"`
	Body      string         `json:"body"`
	Applies   string         `json:"applies"`
	Category  string         `json:"category"`
	CreatedAt time.Time      `json:"created_at"`
	ExpiresAt *time.Time     `json:"expires_at"`
}
type AuditPair struct {
	StructuredConflict bool      `json:"structured_conflict,omitempty"`
	Hi                 AuditFact `json:"hi"`
	Lo                 AuditFact `json:"lo"`
}
type AuditResult struct {
	Hi         int64  `json:"hi"`
	Lo         int64  `json:"lo"`
	Kind       string `json:"kind"`
	Confidence int    `json:"confidence"`
	Reason     string `json:"reason"`
	Suggestion string `json:"suggestion"`
}
type AuditBatch struct {
	Project int64
	Pairs   []AuditPair
	run     int64
	lease   string
	last    bool
}

const (
	auditBatchSize       = 5
	AuditMaxOutputTokens = 4096
)

// Store the full local pass independently of model quotas. Upserts attach
// evidence to an existing AI finding without reopening dismissed pairs.
const recordLocalSQL = localFindingsSQL + `, recorded AS (
 INSERT INTO public.knowledge_audit_pairs AS c(project_id,hi,lo,local_kind,ai_checked,kind,reason,suggestion,confidence)
 SELECT $1,id,other_id,issue,false,'none','','',0 FROM findings WHERE issue IS NOT NULL
 ON CONFLICT(project_id,hi,lo) DO UPDATE SET local_kind=excluded.local_kind
 WHERE c.dismissed_at IS NULL
 RETURNING hi
)
UPDATE public.knowledge_audit_runs SET local_findings=(SELECT count(*) FROM recorded) WHERE id=$5`

// Walk immutable pairs in key order, including unrelated entity names.
// Change jobs have a single new anchor. Use graph neighbors and local
// similarity first and continue via the pair cache instead of an ID cursor. The
// sixth row signals continuation. A manual check may revisit negative results,
// but findings awaiting review and dismissed pairs are never replaced.
const auditPairsSQL = `WITH live AS NOT MATERIALIZED (
 SELECT id,subject_id,object_id,features,status,
 json_build_object('id',id,'subject',subject,'predicate',predicate,'object',object,'body',body,
 'scope',scope,'starts_at',starts_at,'applies',applies,'category',category,'created_at',created_at,'expires_at',expires_at) AS fact
 FROM public.knowledge_live WHERE project_id=$1 AND availability='active' AND id<=$2
)
SELECT json_build_object('hi',a.fact,'lo',b.fact,'structured_conflict',b.structured_conflict)
FROM live a CROSS JOIN LATERAL (
 SELECT x.id,x.fact,coalesce(c.local_kind='conflict',false) AS structured_conflict,CASE WHEN $7='change' THEN
   CASE WHEN a.subject_id IN (x.subject_id,x.object_id) OR a.object_id IN (x.subject_id,x.object_id) THEN 1 ELSE 0 END
   + (SELECT sum(u*v) FROM unnest(a.features,x.features) AS dims(u,v))
 END AS priority FROM live x
 LEFT JOIN public.knowledge_audit_pairs c ON c.project_id=$1 AND c.hi=a.id AND c.lo=x.id
 WHERE x.id<a.id AND (a.id,x.id)>($5::bigint,$6::bigint)
 AND ($4::bigint=0 OR a.id=$4 OR x.id=$4)
 AND ((a.status='active' AND x.status='active') OR c.local_kind='conflict')
 AND c.dismissed_at IS NULL AND (c.hi IS NULL OR NOT c.ai_checked OR
   (c.kind='none' AND ($7='manual' OR ($7='weekly' AND c.checked_at<=now()-interval '6 days'))))
 ORDER BY priority DESC, x.id LIMIT 6
) b
WHERE a.id>$3 AND a.id>=greatest($4,$5)
ORDER BY a.id,b.priority DESC,b.id LIMIT 6`

// Claim a single bounded batch, without holding database locks during inference.
// A lease fences late responses after restart, cancellation or timeout.
func (s *AegissStore) ClaimAudit(ctx context.Context, timeout time.Duration) (*AuditBatch, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var b AuditBatch
	var upper, lower, target, hi, lo int64
	var origin string
	var localPending, ai, budget bool
	err = tx.QueryRowContext(ctx, `SELECT r.project_id,r.id,r.upper_id,r.lower_id,coalesce(r.target,0),r.cursor_hi,r.cursor_lo,r.origin,
 r.local_findings IS NULL,r.ai_enabled AND s.ai_enabled,quota.available
 FROM public.knowledge_audit_runs r JOIN public.knowledge_audit_settings s USING(project_id)
 CROSS JOIN LATERAL (SELECT s.usage_date IS DISTINCT FROM (now() AT TIME ZONE 'Asia/Shanghai')::date OR
 (s.calls<s.daily_limit AND (s.token_limit=0 OR s.estimated_tokens<s.token_limit)) AS available) quota
 WHERE r.state IN ('queued','running') AND r.ready_at<=now()
 AND NOT EXISTS(SELECT 1 FROM public.knowledge_settings k WHERE k.project_id=r.project_id AND NOT k.recall)
 AND (r.local_findings IS NULL OR NOT r.ai_enabled OR quota.available)
 AND NOT EXISTS(SELECT 1 FROM public.knowledge_audit_runs busy WHERE busy.project_id=r.project_id AND busy.state='running' AND busy.id<>r.id)
 ORDER BY r.ready_at,r.id LIMIT 1 FOR UPDATE OF s,r SKIP LOCKED`).
		Scan(&b.Project, &b.run, &upper, &lower, &target, &hi, &lo, &origin, &localPending, &ai, &budget)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if localPending {
		if _, err = tx.ExecContext(ctx, recordLocalSQL, b.Project, upper, lower, target, b.run); err != nil {
			return nil, err
		}
	}
	if !ai {
		if err = finishAudit(ctx, tx, b.run, 0, 0, 0, true); err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	if !budget {
		return nil, tx.Commit()
	}
	if origin == "change" {
		hi, lo = 0, 0
	}
	rows, err := tx.QueryContext(ctx, auditPairsSQL, b.Project, upper, lower, target, hi, lo, origin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Reserve an estimate before dispatch, including the prompt allowance
	// and the maximum output. Provider billing and fallback charges can vary.
	estimate := 512 + AuditMaxOutputTokens
	for rows.Next() {
		var raw []byte
		var pair AuditPair
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &pair); err != nil {
			return nil, err
		}
		if len(b.Pairs) < auditBatchSize {
			estimate += (len(raw) + 1) / 2
		}
		b.Pairs = append(b.Pairs, pair)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	b.last = len(b.Pairs) <= auditBatchSize
	if !b.last {
		b.Pairs = b.Pairs[:auditBatchSize]
	}
	if len(b.Pairs) == 0 {
		if err = finishAudit(ctx, tx, b.run, 0, 0, 0, true); err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.knowledge_audit_settings SET
 estimated_tokens=CASE WHEN usage_date=(now() AT TIME ZONE 'Asia/Shanghai')::date THEN estimated_tokens ELSE 0 END+$2,
 calls=CASE WHEN usage_date=(now() AT TIME ZONE 'Asia/Shanghai')::date THEN calls+1 ELSE 1 END,
 usage_date=(now() AT TIME ZONE 'Asia/Shanghai')::date WHERE project_id=$1`, b.Project, estimate)
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, `UPDATE public.knowledge_audit_runs SET state='running',lease=gen_random_uuid(),
 ready_at=now()+$2::bigint*interval '1 second' WHERE id=$1 RETURNING lease::text`, b.run, int64(timeout.Seconds())+60).Scan(&b.lease)
	if err != nil {
		return nil, err
	}
	return &b, tx.Commit()
}

func finishAudit(ctx context.Context, tx *sql.Tx, run, hi, lo int64, count int, last bool) error {
	_, err := tx.ExecContext(ctx, `WITH finished AS (
 UPDATE public.knowledge_audit_runs SET state=CASE WHEN $5 THEN 'done' ELSE 'queued' END,
 cursor_hi=$2,cursor_lo=$3,compared=compared+$4,attempts=0,ready_at=now(),lease=NULL
 WHERE id=$1 RETURNING project_id,origin,upper_id)
 UPDATE public.knowledge_audit_settings s SET daily_cursor=greatest(daily_cursor,f.upper_id)
 FROM finished f WHERE f.project_id=s.project_id AND f.origin='daily' AND $5`, run, hi, lo, count, last)
	return err
}

func (s *AegissStore) FailAudit(ctx context.Context, b *AuditBatch) error {
	_, err := s.pool.ExecContext(ctx, `UPDATE public.knowledge_audit_runs SET lease=NULL,attempts=attempts+1,
 state=CASE WHEN attempts>=2 THEN 'failed' ELSE 'queued' END,ready_at=now()+interval '1 minute'*(attempts+1)
 WHERE id=$1 AND project_id=$2 AND lease=$3::uuid`, b.run, b.Project, b.lease)
	return err
}

func (s *AegissStore) CompleteAudit(ctx context.Context, b *AuditBatch, results []AuditResult) error {
	if len(results) == 0 || len(results) != len(b.Pairs) {
		return ErrKnowledge
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var run int64
	err = tx.QueryRowContext(ctx, `SELECT r.id FROM public.knowledge_audit_settings s JOIN public.knowledge_audit_runs r USING(project_id)
 WHERE r.id=$1 AND r.project_id=$2 AND r.lease=$3::uuid AND r.state='running' FOR UPDATE OF s,r`, b.run, b.Project, b.lease).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	for i, r := range results {
		if r.Hi != b.Pairs[i].Hi.ID || r.Lo != b.Pairs[i].Lo.ID {
			return ErrKnowledge
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO public.knowledge_audit_pairs AS c(project_id,hi,lo,kind,confidence,reason,suggestion)
 SELECT $1,$2,$3,$4,$5,$6,$7 WHERE
 (SELECT count(*) FROM public.knowledge_live WHERE project_id=$1 AND id IN ($2,$3) AND availability='active' AND ($8 OR status='active'))=2
 ON CONFLICT(project_id,hi,lo) DO UPDATE SET ai_checked=true,kind=excluded.kind,confidence=excluded.confidence,
 reason=excluded.reason,suggestion=excluded.suggestion,checked_at=now() WHERE c.kind='none' AND c.dismissed_at IS NULL`,
			b.Project, r.Hi, r.Lo, r.Kind, r.Confidence, r.Reason, r.Suggestion, b.Pairs[i].StructuredConflict)
		if err != nil {
			return err
		}
	}
	end := results[len(results)-1]
	if err = finishAudit(ctx, tx, run, end.Hi, end.Lo, len(results), b.last); err != nil {
		return err
	}
	return tx.Commit()
}
