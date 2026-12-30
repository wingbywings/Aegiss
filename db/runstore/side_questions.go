package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Autumn-27/norma/llm"
	"github.com/wingbywings/Aegiss/sidequestion"
)

var (
	ErrSideBusy       = errors.New("side question already running in this session")
	ErrSideParentGone = errors.New("side question parent session is missing")
)

func lockSideParent(ctx context.Context, tx *sql.Tx, p sidequestion.Parent) error {
	var id int64
	var err error
	if p.ConversationID > 0 {
		err = tx.QueryRowContext(ctx, `SELECT id FROM public.conversations WHERE id=$1 FOR KEY SHARE`, p.ConversationID).Scan(&id)
	} else if p.ExplorationID > 0 {
		err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE id=$1 FOR KEY SHARE`, p.ExplorationID).Scan(&id)
		if err == nil && p.IntentID > 0 {
			err = tx.QueryRowContext(ctx, `SELECT id FROM public.exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent' AND state<>'deleted' FOR KEY SHARE`, p.IntentID, p.ExplorationID).Scan(&id)
		}
	} else {
		return ErrSideParentGone
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSideParentGone
	}
	return err
}

func nullableSideID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (s *AegissStore) SaveSideSnapshot(ctx context.Context, snap sidequestion.Snapshot) error {
	b, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockSideParent(ctx, tx, snap.Parent); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO public.side_question_sessions(session_key, conversation_id, exploration_id, intent_id, run_id, version, snapshot, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, now())
		ON CONFLICT (session_key) DO UPDATE SET
			run_id = EXCLUDED.run_id,
			version = EXCLUDED.version,
			snapshot = EXCLUDED.snapshot,
			updated_at = now()
		WHERE (side_question_sessions.run_id, side_question_sessions.version) < (EXCLUDED.run_id, EXCLUDED.version)
	`, snap.Parent.Key(), nullableSideID(snap.Parent.ConversationID), nullableSideID(snap.Parent.ExplorationID), nullableSideID(snap.Parent.IntentID), snap.RunID, snap.Version, string(jsonbClean(b)))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) SideSnapshot(ctx context.Context, sessionKey string) (*sidequestion.Snapshot, error) {
	var b []byte
	err := s.pool.QueryRowContext(ctx, `SELECT snapshot FROM public.side_question_sessions WHERE session_key=$1`, sessionKey).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snap sidequestion.Snapshot
	err = json.Unmarshal(b, &snap)
	return &snap, err
}

func (s *AegissStore) SideMemory(ctx context.Context, sessionKey string) (sidequestion.Memory, error) {
	var b []byte
	err := s.pool.QueryRowContext(ctx, `SELECT memory FROM public.side_question_sessions WHERE session_key=$1`, sessionKey).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return sidequestion.Memory{}, nil
	}
	if err != nil {
		return sidequestion.Memory{}, err
	}
	var m sidequestion.Memory
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func (s *AegissStore) SaveSideMemory(ctx context.Context, sessionKey string, m sidequestion.Memory) error {
	b, _ := json.Marshal(m)
	_, err := s.pool.ExecContext(ctx, `UPDATE public.side_question_sessions SET memory=$2::jsonb, updated_at=now() WHERE session_key=$1`, sessionKey, string(jsonbClean(b)))
	return err
}

const sideReqCols = `id, ordinal, session_key, generation, client_id, question, answer, status, error, model, context_info, snapshot_at, created_at, sequence, usage`

func scanSideExchange(sc aegissScanner) (sidequestion.Exchange, error) {
	var e sidequestion.Exchange
	var modelRaw, ctxRaw, usageRaw []byte
	if err := sc.Scan(
		&e.ID, &e.Ordinal, &e.SessionKey, &e.Generation, &e.ClientID, &e.Question,
		&e.Answer, &e.Status, &e.Error, &modelRaw, &ctxRaw, &e.SnapshotAt, &e.CreatedAt, &e.Sequence, &usageRaw,
	); err != nil {
		return e, err
	}
	_ = json.Unmarshal(modelRaw, &e.Model)
	_ = json.Unmarshal(usageRaw, &e.Usage)
	if len(ctxRaw) > 0 && string(ctxRaw) != "{}" {
		_ = json.Unmarshal(ctxRaw, &e.Context)
	}
	return e, nil
}

func (s *AegissStore) StartSideRequest(ctx context.Context, parent sidequestion.Parent, snap sidequestion.Snapshot, clientID, question string) (*sidequestion.Exchange, bool, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if err := lockSideParent(ctx, tx, parent); err != nil {
		return nil, false, err
	}
	var gen int64
	// A first question can race with the first checkpoint. Never overwrite it.
	const sessionLock = `SELECT generation FROM public.side_question_sessions WHERE session_key=$1 FOR UPDATE`
	err = tx.QueryRowContext(ctx, sessionLock, parent.Key()).Scan(&gen)
	if errors.Is(err, sql.ErrNoRows) {
		b, marshalErr := json.Marshal(snap)
		if marshalErr != nil {
			return nil, false, marshalErr
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO public.side_question_sessions(session_key, conversation_id, exploration_id, intent_id, run_id, version, snapshot)
 VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb) ON CONFLICT (session_key) DO NOTHING`, parent.Key(), nullableSideID(parent.ConversationID), nullableSideID(parent.ExplorationID), nullableSideID(parent.IntentID), snap.RunID, snap.Version, string(jsonbClean(b)))
		if err != nil {
			return nil, false, err
		}
		err = tx.QueryRowContext(ctx, sessionLock, parent.Key()).Scan(&gen)
	}
	if err != nil {
		return nil, false, err
	}

	existing, err := scanSideExchange(tx.QueryRowContext(ctx, `
		SELECT `+sideReqCols+` FROM public.side_question_requests
		WHERE session_key=$1 AND generation=$2 AND client_id=$3
	`, parent.Key(), gen, clientID))
	if err == nil {
		_ = tx.Commit()
		return &existing, true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	var runningCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM public.side_question_requests WHERE session_key=$1 AND status='running'`, parent.Key()).Scan(&runningCount); err != nil {
		return nil, false, err
	}
	if runningCount > 0 {
		return nil, false, ErrSideBusy
	}

	id := "sq_" + randomHexID(12)
	modelRaw, _ := json.Marshal(snap.Model)
	ex, err := scanSideExchange(tx.QueryRowContext(ctx, `
		INSERT INTO public.side_question_requests(id, session_key, generation, client_id, question, status, model, snapshot_at)
		VALUES ($1, $2, $3, $4, $5, 'running', $6::jsonb, $7)
		RETURNING `+sideReqCols,
		id, parent.Key(), gen, clientID, utf8Clean(question), string(jsonbClean(modelRaw)), snap.CapturedAt))
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &ex, false, nil
}

func (s *AegissStore) UpdateSideRequest(ctx context.Context, id, status, answer, errMsg string, seq int64, usage llm.Usage, ctxInfo any) error {
	usageRaw, _ := json.Marshal(usage)
	ctxRaw, _ := json.Marshal(ctxInfo)
	if len(ctxRaw) == 0 || string(ctxRaw) == "null" {
		ctxRaw = []byte("{}")
	}
	_, err := s.pool.ExecContext(ctx, `
		UPDATE public.side_question_requests
		SET status=$2, answer=$3, error=$4, sequence=$5, usage=$6::jsonb, context_info=$7::jsonb
		WHERE id=$1
	`, id, status, utf8Clean(answer), utf8Clean(errMsg), seq, string(jsonbClean(usageRaw)), string(jsonbClean(ctxRaw)))
	return err
}

func (s *AegissStore) ListSideRequests(ctx context.Context, sessionKey string, limit int) ([]sidequestion.Exchange, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.QueryContext(ctx, `
		SELECT `+sideReqCols+` FROM public.side_question_requests
		WHERE session_key=$1 ORDER BY ordinal DESC LIMIT $2
	`, sessionKey, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sidequestion.Exchange{}
	for rows.Next() {
		ex, err := scanSideExchange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ex)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}
