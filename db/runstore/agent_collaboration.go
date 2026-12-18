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

type AgentMessage struct {
	Resumed      bool `json:"resumed,omitempty"`
	fresh        bool
	Attachment   int64      `json:"attachment_id,string,omitempty"`
	ContextRound int        `json:"context_round,omitempty"`
	ID           int64      `json:"id,string"`
	Sender       int64      `json:"sender_id,string,omitempty"`
	Recipient    int64      `json:"recipient_id,string"`
	Key          string     `json:"key"`
	Body         string     `json:"body"`
	Expires      time.Time  `json:"expires_at"`
	Ack          *time.Time `json:"acknowledged_at,omitempty"`
	TTL          int64      `json:"-"`
}

const messageFields = "id,coalesce(sender_id,0),recipient_id,message_key,body,expires_at,acknowledged_at,coalesce(context_round,0),coalesce(attachment_id,0),round(extract(epoch FROM expires_at-created_at))::bigint"

func scanMessage(row aegissScanner) (AgentMessage, error) {
	var m AgentMessage
	err := row.Scan(&m.ID, &m.Sender, &m.Recipient, &m.Key, &m.Body, &m.Expires, &m.Ack, &m.ContextRound, &m.Attachment, &m.TTL)
	return m, err
}

func writeAgentMessage(ctx context.Context, tx *sql.Tx, run ProjectRun, from, to int64, key, body string, ttl time.Duration, attachment int64) (AgentMessage, error) {
	// This insert is scoped by both session foreign keys. The earliest expiry
	// applies even when an identical request is delivered more than once.
	m, err := scanMessage(tx.QueryRowContext(ctx, `INSERT INTO public.agent_messages
		(project_id,run_id,sender_id,recipient_id,message_key,body,expires_at,attachment_id)
		VALUES($1,$2,NULLIF($3::bigint,0),$4,$5,$6,clock_timestamp()+$7*interval '1 second',NULLIF($8::bigint,0))
		ON CONFLICT DO NOTHING RETURNING `+messageFields, run.ProjectID, run.ID, from, to, key, body, int64(ttl/time.Second), attachment))
	if !errors.Is(err, sql.ErrNoRows) {
		m.fresh = err == nil
		return m, err
	}
	m, err = scanMessage(tx.QueryRowContext(ctx, `SELECT `+messageFields+` FROM public.agent_messages
		WHERE project_id=$1 AND run_id=$2 AND recipient_id=$3 AND message_key=$4`, run.ProjectID, run.ID, to, key))
	if err == nil && (m.Attachment != attachment || m.Sender != from || m.Body != body || m.TTL != int64(ttl/time.Second)) {
		err = ErrAegissConflict
	}
	return m, err
}

func (s *AegissStore) SendOwnerAgentMessage(ctx context.Context, project, run, to int64, key, body string, ttl time.Duration, attachment int64, replyRevision *int64) (AgentMessage, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return AgentMessage{}, err
	}
	defer tx.Rollback()
	policy, current, err := lockRunControl(ctx, tx, project, run)
	if err != nil {
		return AgentMessage{}, err
	}
	held, err := activeTakeover(ctx, tx, current)
	if err != nil {
		return AgentMessage{}, err
	}
	if held {
		return AgentMessage{}, ErrAegissConflict
	}

	var main bool
	err = tx.QueryRowContext(ctx, `SELECT path='main' AND state='active' FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, run, to).Scan(&main)
	if err != nil {
		return AgentMessage{}, err
	}
	message, err := writeAgentMessage(ctx, tx, current, 0, to, key, body, ttl, attachment)
	if err != nil {
		return AgentMessage{}, err
	}
	// The message and resume share a transaction, so the next planner sees
	// the reply. Replayed messages cannot wake a later question.
	if message.fresh && main && current.State == "waiting" && policy.Resume == "allow" && strings.TrimSpace(body) != "" && (replyRevision == nil || *replyRevision == current.Revision) {
		wait, err := readRunWait(ctx, tx, project, run)
		if err != nil {
			return AgentMessage{}, err
		}
		if wait != nil && wait.NeedsInput {
			c := RunControl{Actor: OwnerControlActor, Revision: current.Revision, Key: fmt.Sprintf("reply:%d:%d", message.ID, current.Revision), Action: "resume", Reason: "main_reply"}
			if _, err := controlQueuedRunTx(ctx, tx, project, run, c); err != nil {
				return AgentMessage{}, err
			}
			message.Resumed = true
		}
	}
	return message, tx.Commit()
}

func (s *AegissStore) ListAgentMessages(ctx context.Context, project, run, session, after int64, limit int) ([]AgentMessage, error) {
	var found int64
	if err := s.pool.QueryRowContext(ctx, `SELECT id FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, run, session).Scan(&found); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+messageFields+` FROM public.agent_messages WHERE project_id=$1 AND run_id=$2 AND recipient_id=$3
		AND id>$4 AND expires_at>clock_timestamp() ORDER BY id LIMIT $5`, project, run, session, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AgentMessage{}
	for rows.Next() {
		item, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) AckAgentMessage(ctx context.Context, project, run, session, id int64) (AgentMessage, error) {
	return scanMessage(s.pool.QueryRowContext(ctx, `UPDATE public.agent_messages SET acknowledged_at=coalesce(acknowledged_at,clock_timestamp())
		WHERE project_id=$1 AND run_id=$2 AND recipient_id=$3 AND id=$4 AND expires_at>clock_timestamp()
		RETURNING `+messageFields, project, run, session, id))
}

type AgentTrace struct {
	ID      int64     `json:"id,string"`
	Session int64     `json:"session_id,string"`
	Kind    string    `json:"kind"`
	Ref     string    `json:"reference"`
	At      time.Time `json:"at"`
}

func (s *AegissStore) SearchAgentTrace(ctx context.Context, project, run, exclude, after int64, query string, limit int) ([]AgentTrace, error) {
	var found int64
	if err := s.pool.QueryRowContext(ctx, `SELECT id FROM public.agent_sessions WHERE project_id=$1 AND run_id=$2 AND id=$3`, project, run, exclude).Scan(&found); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,session_id,kind,reference,created_at FROM public.agent_trace
		WHERE project_id=$1 AND run_id=$2 AND session_id<>$3 AND id>$4
		  AND ($5='' OR strpos(lower(kind||' '||reference),lower($5))>0)
		ORDER BY id LIMIT $6`, project, run, exclude, after, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AgentTrace{}
	for rows.Next() {
		var item AgentTrace
		if err := rows.Scan(&item.ID, &item.Session, &item.Kind, &item.Ref, &item.At); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) RunProposalSnapshot(ctx context.Context, project, run int64) ([]json.RawMessage, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT jsonb_build_object('session_id',session_id::text,'parent_id',parent_id::text,
		'state',state,'steps',(SELECT coalesce(jsonb_agg(step->>'key'),'[]'::jsonb) FROM jsonb_array_elements(steps) step))
		FROM public.agent_proposals WHERE project_id=$1 AND run_id=$2 ORDER BY session_id DESC LIMIT 80`, project, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		items = append(items, raw)
	}
	return items, rows.Err()
}
