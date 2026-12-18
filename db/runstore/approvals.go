package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrApprovalRuleNotFound    = errors.New("approval rule not found")
	ErrApprovalRequestNotFound = errors.New("approval request not found")
	ErrApprovalAlreadyDecided  = errors.New("approval request already decided")
)

type ApprovalRule struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	ToolPattern    string    `json:"tool_pattern"`
	ArgPattern     string    `json:"arg_pattern"`
	Action         string    `json:"action"` // ask | allow | deny
	Enabled        bool      `json:"enabled"`
	ToolMatch      string    `json:"tool_match"`
	MatchType      string    `json:"match_type"`
	Message        string    `json:"message"`
	TimeoutEnabled bool      `json:"timeout_enabled"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	TimeoutAction  string    `json:"timeout_action"`
	Priority       int       `json:"priority"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type ApprovalRequest struct {
	JudgeAttempts  []JudgeAttempt  `json:"judge_attempts,omitempty"`
	ID             int64           `json:"id"`
	ProjectID      *int64          `json:"project_id,omitempty"`
	ExplorationID  *int64          `json:"exploration_id,omitempty"`
	ConversationID *int64          `json:"conversation_id,omitempty"`
	IntentID       *int64          `json:"intent_id,omitempty"`
	Worker         string          `json:"worker"`
	Tool           string          `json:"tool"`
	Input          json.RawMessage `json:"input"`
	RuleID         *int64          `json:"rule_id,omitempty"`
	Reason         string          `json:"reason"`
	Status         string          `json:"status"` // pending | approved | denied | expired
	DecisionSource string          `json:"decision_source"`
	Audit          *InterceptAudit `json:"audit,omitempty"`
	DecisionNote   string          `json:"decision_note"`
	DecidedAt      *time.Time      `json:"decided_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

const approvalRuleCols = `id, name, tool_pattern, arg_pattern, action, enabled, priority, tool_match, match_type, message, timeout_enabled, timeout_seconds, timeout_action, created_at, updated_at`
const approvalReqCols = `id, project_id, exploration_id, conversation_id, intent_id, worker, tool, input, rule_id, reason, status, decision_note, decided_at, created_at, decision_source`

func scanApprovalRule(sc aegissScanner) (*ApprovalRule, error) {
	var r ApprovalRule
	if err := sc.Scan(&r.ID, &r.Name, &r.ToolPattern, &r.ArgPattern, &r.Action, &r.Enabled, &r.Priority, &r.ToolMatch, &r.MatchType, &r.Message, &r.TimeoutEnabled, &r.TimeoutSeconds, &r.TimeoutAction, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	return &r, nil
}

func scanApprovalRequest(sc aegissScanner, detail bool) (*ApprovalRequest, error) {
	var q ApprovalRequest
	var raw []byte
	fields := []any{&q.ID, &q.ProjectID, &q.ExplorationID, &q.ConversationID, &q.IntentID, &q.Worker, &q.Tool, &q.Input, &q.RuleID, &q.Reason, &q.Status, &q.DecisionNote, &q.DecidedAt, &q.CreatedAt, &q.DecisionSource}
	if detail {
		fields = append(fields, &raw)
	}
	if err := sc.Scan(fields...); err != nil {
		return nil, err
	}
	if len(raw) > 2 {
		if err := json.Unmarshal(raw, &q.Audit); err != nil {
			return nil, err
		}
	}
	return &q, nil
}

func (s *AegissStore) ListApprovalRules(ctx context.Context) ([]*ApprovalRule, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+approvalRuleCols+` FROM public.approval_rules ORDER BY priority DESC,id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ApprovalRule{}
	for rows.Next() {
		r, err := scanApprovalRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *AegissStore) SaveApprovalRule(ctx context.Context, r *ApprovalRule) (int64, error) {
	return saveRule(ctx, s.pool, r)
}

type ruleWriter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func saveRule(ctx context.Context, w ruleWriter, r *ApprovalRule) (int64, error) {
	if r.ToolMatch == "" {
		r.ToolMatch = "glob"
	}
	if r.MatchType == "" {
		r.MatchType = "regex"
	}
	if r.TimeoutAction == "" {
		r.TimeoutAction = "deny"
	}
	if r.TimeoutSeconds == 0 {
		r.TimeoutSeconds = 600
	}
	args := []any{utf8Clean(r.Name), r.ToolPattern, r.ArgPattern, r.Action, r.Enabled, r.Priority, r.ToolMatch, r.MatchType, utf8Clean(r.Message), r.TimeoutEnabled, r.TimeoutSeconds, r.TimeoutAction}
	if r.ID == 0 {
		err := w.QueryRowContext(ctx, `INSERT INTO public.approval_rules(name,tool_pattern,arg_pattern,action,enabled,priority,tool_match,match_type,message,timeout_enabled,timeout_seconds,timeout_action)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, args...).Scan(&r.ID)
		return r.ID, err
	}
	res, err := w.ExecContext(ctx, `UPDATE public.approval_rules SET name=$1,tool_pattern=$2,arg_pattern=$3,action=$4,enabled=$5,priority=$6,tool_match=$7,match_type=$8,message=$9,timeout_enabled=$10,timeout_seconds=$11,timeout_action=$12,updated_at=now() WHERE id=$13`, append(args, r.ID)...)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrApprovalRuleNotFound
	}
	return r.ID, nil
}

func (s *AegissStore) DeleteApprovalRule(ctx context.Context, id int64) error {
	res, err := s.pool.ExecContext(ctx, `DELETE FROM public.approval_rules WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrApprovalRuleNotFound
	}
	return nil
}

func (s *AegissStore) CreateApprovalRequest(ctx context.Context, q *ApprovalRequest) (*ApprovalRequest, error) {
	in := jsonbClean(q.Input)
	if q.DecisionSource == "" {
		q.DecisionSource = "manual"
	}
	audit, err := json.Marshal(q.Audit)
	if err != nil {
		return nil, err
	}
	if q.Audit == nil {
		audit = []byte("{}")
	}
	status := q.Status
	if status == "" {
		status = "pending"
	}
	var decided any
	if status != "pending" {
		t := time.Now().UTC()
		decided = t
	}
	return scanApprovalRequest(s.pool.QueryRowContext(ctx, `
		INSERT INTO public.approval_requests(project_id, exploration_id, conversation_id, intent_id, worker, tool, input, rule_id, reason, status, decision_note, decided_at,decision_source,audit)
		VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12,$13,$14::jsonb)
		RETURNING `+approvalReqCols+`,audit`,
		q.ProjectID, q.ExplorationID, q.ConversationID, q.IntentID, utf8Clean(q.Worker), utf8Clean(q.Tool),
		string(in), q.RuleID, utf8Clean(q.Reason), status, utf8Clean(q.DecisionNote), decided, q.DecisionSource, string(jsonbClean(audit))), true)
}

func (s *AegissStore) GetApprovalRequest(ctx context.Context, id int64) (*ApprovalRequest, error) {
	q, err := scanApprovalRequest(s.pool.QueryRowContext(ctx, `SELECT `+approvalReqCols+`,audit FROM public.approval_requests WHERE id=$1`, id), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return q, err
}

// ApprovalOutcome keeps large tool inputs and review evidence off the wait loop.
func (s *AegissStore) ApprovalOutcome(ctx context.Context, id int64) (status string, allow bool, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT status, CASE status
		WHEN 'approved' THEN true
		WHEN 'expired' THEN COALESCE(audit->>'effective_action'='allow', false)
		ELSE false END FROM public.approval_requests WHERE id=$1`, id).Scan(&status, &allow)
	return
}

func (s *AegissStore) ListApprovalRequests(ctx context.Context, projectID int64, status string, limit int) ([]*ApprovalRequest, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	page, err := s.ApprovalHistory(ctx, ApprovalFilter{Project: projectID, Status: status, Size: limit})
	return page.Items, err
}

func (s *AegissStore) DecideApprovalRequest(ctx context.Context, id int64, status, note string) (*ApprovalRequest, error) {
	action := "deny"
	if status == "approved" {
		action = "allow"
	}
	return s.ResolveApproval(ctx, id, status, note, "manual", action)
}
func (s *AegissStore) ResolveApproval(ctx context.Context, id int64, status, note, source, action string) (*ApprovalRequest, error) {
	q, err := scanApprovalRequest(s.pool.QueryRowContext(ctx, `UPDATE public.approval_requests
 SET status=$2,decision_note=$3,decided_at=now(),decision_source=$4,
 audit=audit || jsonb_build_object('effective_action',$5::text,'decision_reason',$3::text,'execution_status',
 CASE WHEN $5='deny' THEN 'not_executed' WHEN audit->>'correlation'='exact' THEN 'awaiting_result' ELSE 'unknown' END)
 WHERE id=$1 AND status='pending' RETURNING `+approvalReqCols+`,audit`, id, status, utf8Clean(note), source, action), true)
	if errors.Is(err, sql.ErrNoRows) {
		existing, gerr := s.GetApprovalRequest(ctx, id)
		if gerr != nil {
			return nil, gerr
		}
		if existing == nil {
			return nil, ErrApprovalRequestNotFound
		}
		return nil, ErrApprovalAlreadyDecided
	}
	return q, err
}

// InterceptContextEntry is a bounded, recorded session event, not model reasoning.
type InterceptContextEntry struct {
	Kind      string `json:"kind"`
	Tool      string `json:"tool,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	Text      string `json:"text"`
	IsError   bool   `json:"is_error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// InterceptAudit is captured at review time. It is deliberately excluded from
// polling/list responses; old rows have no audit instead of reconstructed data.
type JevVerdict struct {
	Choice        string             `json:"choice"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

type InterceptAudit struct {
	JevVerdict       *JevVerdict             `json:"jev_verdict,omitempty"`
	Phase            string                  `json:"phase,omitempty"`
	PolicyDigest     string                  `json:"policy_digest,omitempty"`
	JevRequest       string                  `json:"jev_request,omitempty"`
	RequestDigest    string                  `json:"request_digest,omitempty"`
	EvidenceNotes    []string                `json:"evidence_notes,omitempty"`
	ReviewID         string                  `json:"review_id,omitempty"`
	Failure          string                  `json:"failure,omitempty"`
	JevID            string                  `json:"jev_id,omitempty"`
	JevRevision      int                     `json:"jev_revision,omitempty"`
	RunID            string                  `json:"run_id,omitempty"`
	ToolUseID        string                  `json:"tool_use_id,omitempty"`
	Correlation      string                  `json:"correlation"` // exact | ambiguous | unavailable
	InputDigest      string                  `json:"input_digest"`
	UserMessage      string                  `json:"user_message"`
	UserTruncated    bool                    `json:"user_truncated,omitempty"`
	Context          []InterceptContextEntry `json:"context"`
	ContextTruncated bool                    `json:"context_truncated,omitempty"`
	CapturedAt       time.Time               `json:"captured_at"`
	ModelFallback    bool                    `json:"model_fallback,omitempty"`
	ModelInput       json.RawMessage         `json:"model_input,omitempty"`
	ModelInputDigest string                  `json:"model_input_digest,omitempty"`
	InitialAction    string                  `json:"initial_action"`
	InitialReason    string                  `json:"initial_reason"`
	EffectiveAction  string                  `json:"effective_action,omitempty"`
	DecisionReason   string                  `json:"decision_reason,omitempty"`
	RuleName         string                  `json:"rule_name,omitempty"`
	ConfigDigest     string                  `json:"config_digest,omitempty"`
	ProfileID        int64                   `json:"profile_id,omitempty"`
	ModelName        string                  `json:"model_name,omitempty"`
	Attempts         int                     `json:"attempts,omitempty"`
	InputTokens      int                     `json:"input_tokens,omitempty"`
	OutputTokens     int                     `json:"output_tokens,omitempty"`
	ExecutionStatus  string                  `json:"execution_status"`
	Output           string                  `json:"output,omitempty"`
	OutputTruncated  bool                    `json:"output_truncated,omitempty"`
	ExecutionEndedAt *time.Time              `json:"execution_ended_at,omitempty"`
}

// SeedApprovalRules serializes installations, including concurrent server starts.
// A deleted rule stays deleted after its batch commits.
func (s *AegissStore) SeedApprovalRules(ctx context.Context, key string, rules []*ApprovalRule) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(82435173)`); err != nil {
		return err
	}
	var done bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.system_settings WHERE key=$1 AND lower(value) IN ('true','1','on','yes'))`, key).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	for _, r := range rules {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.approval_rules WHERE name=$1)`, r.Name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err = saveRule(ctx, tx, r); err != nil {
			return fmt.Errorf("seed %s: %w", r.Name, err)
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.system_settings(key,value) VALUES($1,'true') ON CONFLICT(key) DO UPDATE SET value='true',updated_at=now()`, key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) CompleteIntercept(id int64, run, toolID, status, output string, cut bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.pool.ExecContext(ctx, `UPDATE public.approval_requests SET audit=audit||jsonb_build_object('execution_status',$4::text,'output',$5::text,'output_truncated',$6::boolean,'execution_ended_at',now())
 WHERE id=$1 AND audit->>'run_id'=$2 AND audit->>'tool_use_id'=$3 AND audit->>'execution_status'='awaiting_result'`, id, run, toolID, status, utf8Clean(output), cut)
	return err
}

type ApprovalFilter struct {
	Project, Exploration, Conversation int64
	Status, Source, Query, From, To    string
	Page, Size                         int
}
type ApprovalPage struct {
	Items   []*ApprovalRequest `json:"items"`
	Total   int                `json:"total"`
	Pending int                `json:"pending"`
	Page    int                `json:"page"`
	Size    int                `json:"size"`
}

func (s *AegissStore) ApprovalHistory(ctx context.Context, f ApprovalFilter) (ApprovalPage, error) {
	out := ApprovalPage{Items: []*ApprovalRequest{}, Page: max(1, f.Page), Size: min(200, max(1, f.Size))}
	const scope = ` FROM public.approval_requests WHERE ($1::bigint=0 OR project_id=$1)
 AND ($2::bigint=0 OR exploration_id=$2) AND ($3::bigint=0 OR conversation_id=$3)`
	const filter = ` AND ($4='' OR status=$4) AND ($5='' OR decision_source=$5)
 AND ($6='' OR strpos(lower(concat_ws(' ',tool,worker,reason,decision_note,input::text,audit->>'rule_name',id::text)),lower($6))>0)
 AND ($7='' OR created_at >= (nullif($7,'')::date::timestamp AT TIME ZONE 'UTC'))
 AND ($8='' OR created_at < ((nullif($8,'')::date + 1)::timestamp AT TIME ZONE 'UTC'))`
	args := []any{f.Project, f.Exploration, f.Conversation, f.Status, f.Source, strings.TrimSpace(f.Query), f.From, f.To}
	if err := s.pool.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*)`+scope+` AND status='pending')`+scope+filter, args...).Scan(&out.Total, &out.Pending); err != nil {
		return out, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+approvalReqCols+scope+filter+` ORDER BY id DESC LIMIT $9 OFFSET $10`, append(args, out.Size, (out.Page-1)*out.Size)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		q, err := scanApprovalRequest(rows, false)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, q)
	}
	return out, rows.Err()
}

func (s *AegissStore) ConversationApprovalStates(ctx context.Context, id int64) (map[int64]string, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,status FROM public.approval_requests WHERE conversation_id=$1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := map[int64]string{}
	for rows.Next() {
		var request int64
		var status string
		if err := rows.Scan(&request, &status); err != nil {
			return nil, err
		}
		states[request] = status
	}
	return states, rows.Err()
}

func (s *AegissStore) PendingByWorker(ctx context.Context, project, task int64) (map[string]int, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT worker,count(*) FROM public.approval_requests WHERE status='pending'
 AND ($1::bigint=0 OR project_id=$1) AND ($2::bigint=0 OR exploration_id=$2) GROUP BY worker`, project, task)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var worker string
		var n int
		if err = rows.Scan(&worker, &n); err != nil {
			return nil, err
		}
		m[worker] = n
	}
	return m, rows.Err()
}
