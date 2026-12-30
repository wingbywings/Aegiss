package runstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/sidequestion"
)

var ErrSideLookup = errors.New("invalid side lookup")

// This projection deliberately has no workspace, agent or execution handles.
// All queries in one report use the same read-only snapshot, closed before
// handing the material to a model.
type SideEvidence struct {
	AsOf    time.Time         `json:"as_of"`
	Todos   []TodoItem        `json:"todos,omitempty"`
	Status  json.RawMessage   `json:"status"`
	Lookups []json.RawMessage `json:"lookups,omitempty"`
}

const workerScopeSQL = `WITH w AS (
 SELECT n.id,n.exploration_id,n.revision,n.payload,n.state,n.blocked_reason,n.attempt_id AS latest,
 e.revision AS current_revision,a.id AS attempt_id,a.state AS attempt_state,a.started_at,a.finished_at,a.interrupt_cause
 FROM public.exploration_nodes n JOIN public.explorations e ON e.id=n.exploration_id
 LEFT JOIN public.exploration_attempts a ON a.intent_id=n.id AND a.exploration_id=n.exploration_id AND a.revision=n.revision AND a.id=$4
 WHERE e.id=$1 AND n.revision=$2 AND n.id=$3 AND n.kind='intent' AND n.state<>'deleted'
 AND (a.id IS NOT NULL OR ($4=0 AND (n.attempt_id=0 OR n.state='open')))
), steps AS NOT MATERIALIZED (
 SELECT t.id,t.kind,t.tool,t.is_error,t.created_at,
 CASE WHEN t.kind='tool_use' THEN '' ELSE coalesce(nullif(t.detail,''),t.summary) END AS excerpt
 FROM public.task_activities t JOIN w ON t.exploration_id=w.exploration_id AND t.intent_id=w.id AND t.attempt_id=w.attempt_id
 WHERE t.kind IN ('tool_use','tool_result','result','text','error')
), receipts AS NOT MATERIALIZED (
 SELECT r.id,r.tool,r.state,r.started_at,r.finished_at,r.exit_code,r.http_status,r.size_bytes,r.digest,
 CASE WHEN r.tool IN ('Read','Write','Edit','MultiEdit') THEN left(r.target,250) END AS file,
 r.observation->>'returned_at' AS observed_at
 FROM public.execution_receipts r JOIN w ON r.exploration_id=w.exploration_id AND r.attempt_id=w.attempt_id AND r.revision=w.revision
), facts AS NOT MATERIALIZED (
 SELECT n.id,n.state,left(n.payload->>'summary',200) AS summary,left(n.payload->>'evidence',500) AS evidence,
 n.payload->>'confidence' AS confidence,n.payload->'receipt_ids' AS receipt_ids,
 n.payload->>'review_of' AS review_of,n.payload->>'review_result' AS review_result,left(n.payload->>'delivery',250) AS delivery
 FROM public.exploration_nodes n JOIN w ON w.exploration_id=n.exploration_id AND n.revision=w.revision AND n.attempt_id=w.attempt_id
 JOIN public.exploration_edges l ON l.exploration_id=w.exploration_id AND l.src_id=w.id AND l.dst_id=n.id AND l.rel='yields'
 WHERE n.kind='fact'
), artifacts AS NOT MATERIALIZED (
 SELECT d.fact_id,d.goal_id,d.name,d.digest,d.created_at,octet_length(d.content) AS size_bytes,d.content
 FROM public.exploration_deliveries d JOIN facts ON facts.id=d.fact_id
 WHERE d.exploration_id=$1 AND d.revision=$2 AND NOT EXISTS(
 SELECT FROM public.domain_artifacts x WHERE x.source_task=$1 AND x.digest=d.digest AND x.withdrawn_at IS NOT NULL)
) `

const workerStatusSQL = workerScopeSQL + `SELECT jsonb_strip_nulls(jsonb_build_object(
 'intent_id',w.id,'revision',w.revision,'attempt_id',w.attempt_id,
 'summary',left(w.payload->>'summary',300),'assignment',left(w.payload->>'detail',500),
 'state',coalesce(w.attempt_state,w.state),'started_at',w.started_at,'finished_at',w.finished_at,
 'interrupt_cause',w.interrupt_cause,'blocked_reason',CASE WHEN w.latest=$4 AND w.state<>'open' THEN left(w.blocked_reason,400) END,
 'review_goal',w.payload->>'review_goal_id',
 'original_claim',(SELECT jsonb_build_object('id',f.id,'claim',left(f.payload->>'summary',300),'evidence',left(f.payload->>'evidence',400))
 FROM public.exploration_nodes f WHERE f.exploration_id=w.exploration_id AND f.revision=w.revision AND f.kind='fact' AND f.id::text=w.payload->>'review_of'),
 'pending_approvals',coalesce((SELECT jsonb_agg(q) FROM (SELECT id,tool,left(reason,160) AS reason,created_at FROM public.approval_requests
 WHERE exploration_id=w.exploration_id AND intent_id=w.id AND status='pending' AND created_at>=w.started_at
 AND w.latest=w.attempt_id AND w.attempt_state='running' AND w.revision=w.current_revision ORDER BY id DESC LIMIT 5) q),'[]'),
 'latest_steps',(SELECT jsonb_agg(t) FROM (SELECT id,kind,tool,is_error,left(excerpt,220) AS excerpt,created_at FROM steps ORDER BY id DESC LIMIT 6)t),
 'last_error',(SELECT jsonb_build_object('id',id,'error',left(excerpt,350)) FROM steps WHERE is_error ORDER BY id DESC LIMIT 1),
 'output',(SELECT jsonb_build_object('id',id,'text',left(excerpt,500)) FROM steps WHERE kind IN ('text','result') ORDER BY id DESC LIMIT 1),
 'receipts',(SELECT jsonb_agg(t) FROM (SELECT *,count(*) OVER() AS total FROM receipts ORDER BY id DESC LIMIT 6)t),
 'facts',(SELECT jsonb_agg(t) FROM (SELECT *,count(*) OVER() AS total FROM facts ORDER BY id DESC LIMIT 5)t),
 'artifacts',(SELECT jsonb_agg(t) FROM (SELECT fact_id,goal_id,name,digest,size_bytes,created_at FROM artifacts ORDER BY fact_id DESC LIMIT 6)t)
 )) FROM w`

func ValidSideLookup(p sidequestion.Parent, q sidequestion.Source) bool {
	if q.ID < 0 || q.Before < 0 || q.Offset < 0 || q.Offset > 1<<20 || utf8.RuneCountInString(q.Query) > 80 || strings.ContainsRune(q.Query, 0) {
		return false
	}
	if p.IntentID == 0 {
		return p.Role == "planner" && q.Kind == "node" && q.ID > 0 && q.Before == 0 && q.Offset == 0 && q.Query == ""
	}
	if p.AttemptID == 0 {
		return false
	}
	switch q.Kind {
	case "trace":
		return q.Offset == 0 && (q.ID == 0 || (q.Query == "" && q.Before == 0))
	case "receipts", "facts", "artifacts":
		return q.Offset == 0 && q.Query == "" && (q.ID == 0 || q.Before == 0)
	case "excerpt":
		return q.ID > 0 && q.Query == "" && q.Before == 0
	}
	return false
}

func (s *AegissStore) ReadSideEvidence(ctx context.Context, scope SideScope, queries []sidequestion.Source, redact func(string) string) (SideEvidence, error) {
	var report SideEvidence
	if len(queries) > 3 || scope.ExplorationID <= 0 || scope.Revision <= 0 || (scope.IntentID == 0 && scope.Role != "planner") || redact == nil {
		return report, ErrSideLookup
	}
	for _, q := range queries {
		if !ValidSideLookup(scope.Parent, q) {
			return report, ErrSideLookup
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision,transaction_timestamp() FROM public.explorations WHERE id=$1 AND project_id=$2`, scope.ExplorationID, scope.Project).Scan(&rev, &report.AsOf); err != nil {
		return report, err
	}
	var raw []byte
	if scope.IntentID == 0 {
		if rev != scope.Revision {
			return report, ErrAegissStale
		}
		var detail string
		err = tx.QueryRowContext(ctx, `SELECT a.detail FROM public.task_activities a WHERE a.exploration_id=$1
 AND a.worker='planner' AND a.kind='tool_use' AND a.tool='TodoWrite' AND a.intent_id IS NULL
 AND a.created_at>=coalesce((SELECT max(created_at) FROM public.exploration_revisions WHERE exploration_id=$1),'-infinity')
 AND EXISTS (SELECT FROM public.task_activities b WHERE b.exploration_id=a.exploration_id AND b.tool_use_id=a.tool_use_id
 AND b.worker=a.worker AND b.kind='tool_result' AND b.id>a.id AND NOT b.is_error AND a.tool_use_id<>'')
 ORDER BY a.id DESC LIMIT 1`, scope.ExplorationID).Scan(&detail)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return report, err
		}
		if todos, ok := ParseTodoWriteInput(detail); ok {
			for _, item := range todos[:min(12, len(todos))] {
				item.Content = sideShort(redact(item.Content), 180)
				item.Status = sideShort(redact(item.Status), 30)
				report.Todos = append(report.Todos, item)
			}
		}
		var project int64
		err = tx.QueryRowContext(ctx, plannerStatusSQL, scope.ExplorationID, UnconfirmedOperationSummary, "", 0, scope.Project).Scan(&project, &raw)
	} else {
		err = tx.QueryRowContext(ctx, workerStatusSQL, scope.ExplorationID, scope.Revision, scope.IntentID, scope.AttemptID).Scan(&raw)
	}
	if err != nil {
		return report, err
	}
	report.Status, err = credential.RedactJSONStrings(raw, redact)
	if err != nil {
		return report, err
	}
	for _, q := range queries {
		data, err := sideLookup(ctx, tx, scope, q, redact)
		if err != nil {
			return report, err
		}
		data, err = credential.RedactJSONStrings(data, redact)
		if err != nil {
			return report, err
		}
		record, err := json.Marshal(struct {
			Source  sidequestion.Source `json:"source"`
			Records json.RawMessage     `json:"records"`
		}{q, data})
		if err != nil {
			return report, err
		}
		report.Lookups = append(report.Lookups, record)
	}
	return report, tx.Commit()
}

func sideLookup(ctx context.Context, tx *sql.Tx, p SideScope, q sidequestion.Source, redact func(string) string) ([]byte, error) {
	var data []byte
	args := []any{p.ExplorationID, p.Revision, p.IntentID, p.AttemptID, q.ID}
	var query string
	switch q.Kind {
	case "node":
		err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT jsonb_build_object('id',id,'kind',kind,'state',state,'summary',left(payload->>'summary',400),
 'detail',left(payload->>'detail',500),'evidence',left(payload->>'evidence',500),'confidence',payload->>'confidence',
 'review_result',payload->>'review_result','blocked_reason',left(blocked_reason,300),
 'links',(SELECT jsonb_agg(l) FROM (SELECT e.src_id,e.rel,e.dst_id FROM public.exploration_edges e
 JOIN public.exploration_nodes other ON other.id=CASE WHEN e.src_id=$3 THEN e.dst_id ELSE e.src_id END
 WHERE e.exploration_id=$1 AND (e.src_id=$3 OR e.dst_id=$3) AND other.exploration_id=$1
 AND other.revision=$2 AND other.state<>'deleted' ORDER BY e.created_at DESC LIMIT 20)l))
 FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=$2 AND id=$3 AND state<>'deleted'),'null')`, p.ExplorationID, p.Revision, q.ID).Scan(&data)
		return data, err
	case "excerpt":
		// Read only a verified archive. Redact before slicing so offset cannot
		// reveal a credential in pieces. Binary and oversized deliveries fail closed.
		var body []byte
		err := tx.QueryRowContext(ctx, workerScopeSQL+`SELECT content FROM artifacts WHERE fact_id=$5 AND size_bytes<=1048576 AND digest=encode(sha256(content),'hex') ORDER BY goal_id LIMIT 1`, args...).Scan(&body)
		if errors.Is(err, sql.ErrNoRows) {
			return []byte("null"), nil
		}
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
			return []byte("null"), nil
		}
		text := []rune(redact(string(body)))
		end := min(len(text), q.Offset+1800)
		return json.Marshal(map[string]any{"excerpt": string(text[min(q.Offset, end):end]), "end": end, "more": end < len(text)})
	case "trace":
		query = `SELECT id,kind,tool,is_error,created_at,left(excerpt,CASE WHEN $5>0 THEN 1800 ELSE 360 END) AS excerpt FROM steps
 WHERE ($5::bigint=0 OR id=$5) AND ($6::bigint=0 OR id<$6)
 AND ($7::text='' OR strpos(lower(tool||' '||left(excerpt,4096)),lower($7))>0) ORDER BY id DESC LIMIT 8`
	case "receipts", "facts", "artifacts":
		// Identifiers come only from these fixed projections, never the request.
		fields := map[string]string{"receipts": "* FROM receipts", "facts": "* FROM facts", "artifacts": "fact_id AS id,goal_id,name,digest,size_bytes,created_at FROM artifacts"}
		query = `SELECT * FROM (SELECT ` + fields[q.Kind] + `) f WHERE ($5::bigint=0 OR id=$5) AND ($6::bigint=0 OR id<$6) ORDER BY id DESC LIMIT 6`
	default:
		return nil, ErrSideLookup
	}
	args = append(args, q.Before)
	if q.Kind == "trace" {
		args = append(args, q.Query)
	}
	err := tx.QueryRowContext(ctx, workerScopeSQL+`SELECT coalesce(jsonb_agg(t),'[]') FROM (`+query+`)t`, args...).Scan(&data)
	return data, err
}

func sideShort(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
