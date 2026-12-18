package runstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type LLMRecord struct {
	ID           int64     `json:"id"`
	ProjectID    *int64    `json:"project_id,omitempty"`
	RunID        *int64    `json:"run_id,omitempty"`
	Ts           time.Time `json:"ts"`
	Model        string    `json:"model"`
	ProfileName  string    `json:"profile_name,omitempty"`
	SessionID    string    `json:"session_id"`
	Worker       string    `json:"worker,omitempty"`
	LatencyMs    int       `json:"latency_ms"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	CacheRead    int       `json:"cache_read"`
	CacheWrite   int       `json:"cache_write"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty"`
	RequestBody  string    `json:"request_body,omitempty"`
	ResponseBody string    `json:"response_body,omitempty"`
	RawRequest   string    `json:"raw_request,omitempty"`
	RawResponse  string    `json:"raw_response,omitempty"`
}

func (s *AegissStore) LLMRecordingEnabled(ctx context.Context) bool {
	enabled, _, err := s.RecordingStatus(ctx)
	return err == nil && enabled
}

func (s *AegissStore) SetLLMRecordingEnabled(ctx context.Context, enabled bool) error {
	return s.SetRecording(ctx, enabled, 0)
}

func (s *AegissStore) InsertLLMRecord(ctx context.Context, r *LLMRecord) error {
	if s == nil || r == nil {
		return nil
	}
	return s.pool.QueryRowContext(ctx, `
		INSERT INTO public.llm_records(
			project_id, run_id, model, profile_name, session_id, worker,
			latency_ms, input_tokens, output_tokens, cache_read, cache_write,
			status, error, request_body, response_body, raw_request, raw_response
		) VALUES (
			$1,$2,$3,NULLIF($4,''),$5,NULLIF($6,''),
			$7,$8,$9,$10,$11,
			$12,NULLIF($13,''),NULLIF($14,''),NULLIF($15,''),NULLIF($16,''),NULLIF($17,'')
		) RETURNING id
	`,
		r.ProjectID, r.RunID, r.Model, r.ProfileName, r.SessionID, r.Worker,
		r.LatencyMs, r.InputTokens, r.OutputTokens, r.CacheRead, r.CacheWrite,
		r.Status, r.Error, r.RequestBody, r.ResponseBody, r.RawRequest, r.RawResponse,
	).Scan(&r.ID)
}

func (s *AegissStore) ListLLMRecords(ctx context.Context, projectID int64, runID int64, model, session string, page, size int) ([]LLMRecord, int, error) {
	return s.FilterLLMRecords(ctx, projectID, runID, model, session, page, size, RecordFilter{})
}

type RecordFilter struct {
	Status   string
	From, To time.Time
}

func (s *AegissStore) FilterLLMRecords(ctx context.Context, projectID, runID int64, model, session string, page, size int, f RecordFilter) ([]LLMRecord, int, error) {
	if size <= 0 {
		size = 50
	}
	if size > 200 {
		size = 200
	}
	if page < 0 {
		page = 0
	}
	offset := page * size
	where := `WHERE true`
	var args []any
	argN := 1
	if projectID > 0 {
		where += fmt.Sprintf(` AND project_id = $%d`, argN)
		args = append(args, projectID)
		argN++
	}
	if runID > 0 {
		where += fmt.Sprintf(` AND run_id = $%d`, argN)
		args = append(args, runID)
		argN++
	}
	if model != "" {
		where += fmt.Sprintf(` AND model = $%d`, argN)
		args = append(args, model)
		argN++
	}
	if session != "" {
		where += fmt.Sprintf(` AND session_id ILIKE $%d`, argN)
		args = append(args, "%"+session+"%")
		argN++
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where += fmt.Sprintf(" AND status=$%d", argN)
		argN++
	}
	if !f.From.IsZero() {
		args = append(args, f.From)
		where += fmt.Sprintf(" AND ts>=$%d", argN)
		argN++
	}
	if !f.To.IsZero() {
		args = append(args, f.To)
		where += fmt.Sprintf(" AND ts<=$%d", argN)
		argN++
	}
	var total int
	if err := s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.llm_records `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf(`
		SELECT id, project_id, run_id, ts, COALESCE(model,''), COALESCE(profile_name,''),
			COALESCE(session_id,''), COALESCE(worker,''), latency_ms,
			input_tokens, output_tokens, cache_read, cache_write,
			COALESCE(status,''), COALESCE(error,'')
		FROM public.llm_records %s
		ORDER BY id DESC LIMIT $%d OFFSET $%d`, where, argN, argN+1)
	rows, err := s.pool.QueryContext(ctx, query, append(args, size, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []LLMRecord{}
	for rows.Next() {
		var r LLMRecord
		if err := rows.Scan(
			&r.ID, &r.ProjectID, &r.RunID, &r.Ts, &r.Model, &r.ProfileName,
			&r.SessionID, &r.Worker, &r.LatencyMs,
			&r.InputTokens, &r.OutputTokens, &r.CacheRead, &r.CacheWrite,
			&r.Status, &r.Error,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s *AegissStore) GetLLMRecord(ctx context.Context, id int64) (*LLMRecord, error) {
	var r LLMRecord
	err := s.pool.QueryRowContext(ctx, `
		SELECT id, project_id, run_id, ts, COALESCE(model,''), COALESCE(profile_name,''),
			COALESCE(session_id,''), COALESCE(worker,''), latency_ms,
			input_tokens, output_tokens, cache_read, cache_write,
			COALESCE(status,''), COALESCE(error,''),
			COALESCE(request_body,''), COALESCE(response_body,''),
			COALESCE(raw_request,''), COALESCE(raw_response,'')
		FROM public.llm_records WHERE id=$1
	`, id).Scan(
		&r.ID, &r.ProjectID, &r.RunID, &r.Ts, &r.Model, &r.ProfileName,
		&r.SessionID, &r.Worker, &r.LatencyMs,
		&r.InputTokens, &r.OutputTokens, &r.CacheRead, &r.CacheWrite,
		&r.Status, &r.Error,
		&r.RequestBody, &r.ResponseBody,
		&r.RawRequest, &r.RawResponse,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func (s *AegissStore) RecordingStatus(ctx context.Context) (bool, *time.Time, error) {
	var enabled bool
	var until *time.Time
	err := s.pool.QueryRowContext(ctx, `SELECT COALESCE((SELECT lower(trim(value)) IN ('1','true','on','yes') FROM public.system_settings WHERE key=$1),false),
 (SELECT NULLIF(value,'')::timestamptz FROM public.system_settings WHERE key='llm_record_until')`, SettingLLMRecording).Scan(&enabled, &until)
	if until != nil && !time.Now().Before(*until) {
		return false, nil, err
	}
	return enabled, until, err
}
func (s *AegissStore) SetRecording(ctx context.Context, enabled bool, minutes int) error {
	expires := ""
	if enabled && minutes > 0 {
		expires = time.Now().Add(time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339)
	}
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.system_settings(key,value) VALUES($1,$2),('llm_record_until',$3)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=now()`, SettingLLMRecording, fmt.Sprint(enabled), expires)
	return err
}
func (s *AegissStore) RecordingBytes(ctx context.Context) (int64, error) {
	var n int64
	err := s.pool.QueryRowContext(ctx, "SELECT pg_total_relation_size('public.llm_records')").Scan(&n)
	return n, err
}
