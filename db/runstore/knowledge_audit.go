package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type AuditSettings struct {
	AIEnabled  bool `json:"ai_enabled"`
	OnChange   bool `json:"on_change"`
	Daily      bool `json:"daily"`
	Weekly     bool `json:"weekly"`
	Manual     bool `json:"manual"`
	Hour       int  `json:"hour"`
	WeekDay    int  `json:"week_day"`
	DailyLimit int  `json:"daily_limit"`
	TokenLimit int  `json:"token_limit"`
	Revision   int  `json:"revision"`
}

func (s *AegissStore) AuditSettings(ctx context.Context, p int64) (v AuditSettings, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT coalesce(ai_enabled,false),coalesce(on_change,false),daily_at IS NOT NULL,weekly_at IS NOT NULL,
 coalesce(manual,false),coalesce(scan_hour,2),coalesce(week_day,0),coalesce(daily_limit,50),coalesce(token_limit,0),coalesce(a.revision,0)
 FROM public.projects p LEFT JOIN public.knowledge_audit_settings a ON a.project_id=p.id WHERE p.id=$1`, p).
		Scan(&v.AIEnabled, &v.OnChange, &v.Daily, &v.Weekly, &v.Manual, &v.Hour, &v.WeekDay, &v.DailyLimit, &v.TokenLimit, &v.Revision)
	return
}

var auditZone = time.FixedZone("UTC+8", 8*3600)

func nextAudit(now time.Time, hour, weekday int) time.Time {
	now = now.In(auditZone)
	at := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, auditZone)
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	if weekday >= 0 {
		at = at.AddDate(0, 0, (weekday-int(at.Weekday())+7)%7)
	}
	return at
}

// Keep trigger preferences and usage counters. Invalidate every outstanding
// lease, including work left behind by older versions that ran with recall off.
func resetAuditSchedule(ctx context.Context, tx *sql.Tx, p int64, resume bool) error {
	var hour, day int
	err := tx.QueryRowContext(ctx, `SELECT scan_hour,week_day FROM public.knowledge_audit_settings
 WHERE project_id=$1 FOR UPDATE`, p).Scan(&hour, &day)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.knowledge_audit_runs SET state='cancelled',lease=NULL
 WHERE project_id=$1 AND state IN ('queued','running')`, p); err != nil {
		return err
	}
	if resume {
		now := time.Now()
		_, err = tx.ExecContext(ctx, `UPDATE public.knowledge_audit_settings SET
 daily_at=CASE WHEN daily_at IS NOT NULL THEN $2::timestamptz END,
 weekly_at=CASE WHEN weekly_at IS NOT NULL THEN $3::timestamptz END WHERE project_id=$1`,
			p, nextAudit(now, hour, -1), nextAudit(now, hour, day))
	}
	return err
}

func (s *AegissStore) SaveAuditSettings(ctx context.Context, p int64, v AuditSettings) (AuditSettings, error) {
	if v.Hour < 0 || v.Hour > 23 || v.WeekDay < 0 || v.WeekDay > 6 || v.DailyLimit < 1 || v.DailyLimit > 10000 || v.TokenLimit < 0 || v.TokenLimit > 1_000_000_000 || v.Revision < 0 {
		return v, ErrKnowledge
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return v, err
	}
	defer tx.Rollback()
	// Serialize with the insert of a verified version when establishing the initial watermark.
	memory, err := lockKnowledgeSettings(ctx, tx, p)
	if err != nil {
		return v, err
	}
	if !memory.Recall {
		return v, ErrMemoryDisabled
	}
	if v.Revision == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO public.knowledge_audit_settings(project_id,revision,scan_hour,week_day,daily_limit)
 VALUES($1,0,2,0,50) ON CONFLICT DO NOTHING`, p)
		if err != nil {
			return v, err
		}
	}
	now := time.Now()
	err = tx.QueryRowContext(ctx, `UPDATE public.knowledge_audit_settings SET on_change=$2,manual=$3,ai_enabled=$13,
 daily_cursor=CASE WHEN $4 AND daily_at IS NULL THEN (SELECT coalesce(max(id),0) FROM public.knowledge_versions WHERE project_id=$1) ELSE daily_cursor END,
 daily_at=CASE WHEN $4 THEN CASE WHEN scan_hour=$6 THEN coalesce(daily_at,$9) ELSE $9 END END,
 weekly_at=CASE WHEN $5 THEN CASE WHEN scan_hour=$6 AND week_day=$7 THEN coalesce(weekly_at,$10) ELSE $10 END END,
 scan_hour=$6,week_day=$7,daily_limit=$8,token_limit=$12,revision=revision+1 WHERE project_id=$1 AND revision=$11 RETURNING revision`,
		p, v.OnChange, v.Manual, v.Daily, v.Weekly, v.Hour, v.WeekDay, v.DailyLimit, nextAudit(now, v.Hour, -1), nextAudit(now, v.Hour, v.WeekDay), v.Revision, v.TokenLimit, v.AIEnabled).Scan(&v.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrAegissStale
	}
	if err != nil {
		return v, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.knowledge_audit_runs SET state='cancelled',lease=NULL
 WHERE project_id=$1 AND state IN ('queued','running') AND NOT
 CASE origin WHEN 'change' THEN $2::boolean WHEN 'manual' THEN $3::boolean WHEN 'daily' THEN $4::boolean ELSE $5::boolean END`, p, v.OnChange, v.Manual, v.Daily, v.Weekly)
	if err != nil {
		return v, err
	}
	if !v.AIEnabled {
		// Fence a late model reply while allowing outstanding local checks to finish.
		if _, err = tx.ExecContext(ctx, `UPDATE public.knowledge_audit_runs SET ai_enabled=false,lease=NULL,state='queued',ready_at=now()
 WHERE project_id=$1 AND ai_enabled AND state IN ('queued','running')`, p); err != nil {
			return v, err
		}
	}
	return v, tx.Commit()
}

var ErrAuditDisabled = errors.New("manual memory checks disabled")

func (s *AegissStore) QueueAudit(ctx context.Context, p, target int64) (int64, error) {
	if target < 0 {
		return 0, ErrKnowledge
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	memory, err := lockKnowledgeSettings(ctx, tx, p)
	if err != nil {
		return 0, err
	}
	if !memory.Recall {
		return 0, ErrMemoryDisabled
	}
	var enabled, ai bool
	err = tx.QueryRowContext(ctx, `SELECT manual,ai_enabled FROM public.knowledge_audit_settings WHERE project_id=$1 FOR UPDATE`, p).Scan(&enabled, &ai)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
		return 0, ErrAuditDisabled
	}
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO public.knowledge_audit_runs(project_id,origin,target,upper_id,ai_enabled)
 SELECT $1,'manual',nullif($2::bigint,0),(SELECT coalesce(max(id),0) FROM public.knowledge_versions WHERE project_id=$1),$3
 WHERE $2=0 OR EXISTS(SELECT 1 FROM public.knowledge_live WHERE project_id=$1 AND id=$2 AND availability='active')
 ON CONFLICT DO NOTHING RETURNING id`, p, target, ai).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrAegissStale
	}
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Coalesce missed periods on restart. Only a successfully completed daily run
// advances daily_cursor. The queue and next fire times commit together.
func (s *AegissStore) ScheduleAudits(ctx context.Context, now time.Time) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var p int64
	var daily, weekly bool
	var hour, day int
	err = tx.QueryRowContext(ctx, `SELECT project_id,coalesce(daily_at<=$1,false),coalesce(weekly_at<=$1,false),scan_hour,week_day
 FROM public.knowledge_audit_settings s WHERE (daily_at<=$1 OR weekly_at<=$1)
 AND NOT EXISTS (SELECT 1 FROM public.knowledge_settings k WHERE k.project_id=s.project_id AND NOT k.recall)
 ORDER BY least(daily_at,weekly_at) LIMIT 1 FOR UPDATE SKIP LOCKED`, now).Scan(&p, &daily, &weekly, &hour, &day)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.knowledge_audit_runs(project_id,origin,lower_id,upper_id,ai_enabled)
 SELECT project_id,kind,CASE WHEN kind='daily' THEN daily_cursor ELSE 0 END,
 (SELECT coalesce(max(id),0) FROM public.knowledge_versions WHERE project_id=$1),ai_enabled
 FROM public.knowledge_audit_settings CROSS JOIN (VALUES ('daily',$2::boolean),('weekly',$3::boolean)) x(kind,due)
 WHERE project_id=$1 AND due AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=$1),true)
 ON CONFLICT DO NOTHING`, p, daily, weekly)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.knowledge_audit_settings SET
 daily_at=CASE WHEN $2 THEN $4 ELSE daily_at END,weekly_at=CASE WHEN $3 THEN $5 ELSE weekly_at END WHERE project_id=$1`,
		p, daily, weekly, nextAudit(now, hour, -1), nextAudit(now, hour, day))
	if err != nil {
		return err
	}
	return tx.Commit()
}

const auditEnabledSQL = `coalesce(k.recall,true) AND
 (coalesce(s.manual,false) OR coalesce(s.on_change,false) OR s.daily_at IS NOT NULL OR s.weekly_at IS NOT NULL)`

func (s *AegissStore) KnowledgeRecallStatus(ctx context.Context, p int64) (recall, audit bool, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT coalesce(k.recall,true), `+auditEnabledSQL+`
 FROM public.projects p LEFT JOIN public.knowledge_settings k ON k.project_id=p.id
 LEFT JOIN public.knowledge_audit_settings s ON s.project_id=p.id WHERE p.id=$1`, p).Scan(&recall, &audit)
	return
}

func (s *AegissStore) AuditOverview(ctx context.Context, p int64, beforeHi, beforeLo int64) (out json.RawMessage, err error) {
	err = s.pool.QueryRowContext(ctx, `WITH review AS (
 SELECT r.hi,r.lo,r.local_kind,r.ai_checked,r.kind,r.reason,r.suggestion,r.confidence,r.checked_at,
 json_build_object('subject',a.subject,'kind',a.kind,'predicate',a.predicate,'object',a.object,
 'scope',a.scope,'starts_at',a.starts_at,'expires_at',a.expires_at) AS hi_details,
 json_build_object('subject',b.subject,'kind',b.kind,'predicate',b.predicate,'object',b.object,
 'scope',b.scope,'starts_at',b.starts_at,'expires_at',b.expires_at) AS lo_details,
 a.body AS hi_body,b.body AS lo_body,a.applies AS hi_scope,b.applies AS lo_scope,
 count(*) OVER() AS remaining
 FROM public.knowledge_audit_pairs r
 JOIN public.knowledge_live a ON (a.project_id,a.id)=(r.project_id,r.hi)
 JOIN public.knowledge_live b ON (b.project_id,b.id)=(r.project_id,r.lo)
 WHERE r.project_id=$1 AND (r.local_kind IS NOT NULL OR r.kind<>'none') AND r.dismissed_at IS NULL
 AND a.availability='active' AND b.availability='active' AND ($2::bigint=0 OR (r.hi,r.lo)<($2,$3::bigint))
 ORDER BY r.hi DESC,r.lo DESC LIMIT 20
 ), runs AS (
 SELECT id,origin,target,state,compared,created_at,ai_enabled,local_findings FROM public.knowledge_audit_runs
 WHERE project_id=$1 ORDER BY state IN ('queued','running') DESC,id DESC LIMIT 5
 )
 SELECT json_build_object(
 'enabled',`+auditEnabledSQL+`,
 'ai_enabled',coalesce(s.ai_enabled,false),
 'manual',coalesce(s.manual,false) AND coalesce(k.recall,true),
 'calls',CASE WHEN usage_date=(now() AT TIME ZONE 'Asia/Shanghai')::date THEN calls ELSE 0 END,
 'estimated_tokens',CASE WHEN usage_date=(now() AT TIME ZONE 'Asia/Shanghai')::date THEN estimated_tokens ELSE 0 END,
 'token_limit',coalesce(s.token_limit,0),'daily_limit',coalesce(s.daily_limit,50),'runs',coalesce((SELECT json_agg(runs) FROM runs),'[]'),
 'findings',coalesce((SELECT json_agg(review ORDER BY hi DESC,lo DESC) FROM review),'[]'))
 FROM public.projects p LEFT JOIN public.knowledge_audit_settings s ON s.project_id=p.id
 LEFT JOIN public.knowledge_settings k ON k.project_id=p.id WHERE p.id=$1`, p, beforeHi, beforeLo).Scan(&out)
	return
}

func (s *AegissStore) DismissAudit(ctx context.Context, p, hi, lo int64) error {
	var id int64
	err := s.pool.QueryRowContext(ctx, `UPDATE public.knowledge_audit_pairs SET dismissed_at=now()
 WHERE project_id=$1 AND hi=$2 AND lo=$3 AND dismissed_at IS NULL AND (local_kind IS NOT NULL OR kind<>'none')
 AND (SELECT count(*) FROM public.knowledge_live WHERE project_id=$1 AND id IN ($2,$3) AND availability='active')=2 RETURNING hi`, p, hi, lo).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}
