package runstore

import (
	"context"
	"time"
)

type JudgeAttempt struct {
	Phase                              string    `json:"phase"`
	ReviewID                           string    `json:"review_id"`
	Number                             int       `json:"attempt"`
	Project, Exploration, Conversation int64     `json:"-"`
	Reviewer                           string    `json:"reviewer"`
	Revision                           int       `json:"revision,omitempty"`
	Model                              string    `json:"model"`
	Status                             string    `json:"status"`
	Failure                            string    `json:"failure,omitempty"`
	Latency                            int64     `json:"latency_ms"`
	Input                              int       `json:"input_tokens"`
	Output                             int       `json:"output_tokens"`
	CacheRead                          int       `json:"cache_read"`
	CacheWrite                         int       `json:"cache_write"`
	RequestDigest                      string    `json:"request_digest,omitempty"`
	CreatedAt                          time.Time `json:"created_at"`
}

func (s *AegissStore) RecordJudgeAttempt(ctx context.Context, a JudgeAttempt) error {
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.approval_judge_attempts
 (review_id,attempt,project_id,exploration_id,conversation_id,reviewer,revision,model,status,failure,latency_ms,input_tokens,output_tokens,cache_read,cache_write,request_digest,created_at,phase)
 VALUES($1,$2,nullif($3::bigint,0),nullif($4::bigint,0),nullif($5::bigint,0),$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,coalesce(nullif($18,''),'unknown'))`,
		a.ReviewID, a.Number, a.Project, a.Exploration, a.Conversation, a.Reviewer, a.Revision, a.Model, a.Status, a.Failure, a.Latency, max(0, a.Input), max(0, a.Output), max(0, a.CacheRead), max(0, a.CacheWrite), a.RequestDigest, a.CreatedAt, a.Phase)
	return err
}

func (s *AegissStore) JudgeAttempts(ctx context.Context, id string) ([]JudgeAttempt, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT attempt,reviewer,revision,model,status,failure,latency_ms,input_tokens,output_tokens,cache_read,cache_write,request_digest,created_at,phase FROM public.approval_judge_attempts WHERE review_id=$1 AND status<>'legacy' ORDER BY attempt`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []JudgeAttempt
	for rows.Next() {
		a := JudgeAttempt{ReviewID: id}
		if err := rows.Scan(&a.Number, &a.Reviewer, &a.Revision, &a.Model, &a.Status, &a.Failure, &a.Latency, &a.Input, &a.Output, &a.CacheRead, &a.CacheWrite, &a.RequestDigest, &a.CreatedAt, &a.Phase); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

type UsageCounts struct {
	LocalFailures int   `json:"local_failures"`
	Started       int   `json:"started"`
	Responses     int   `json:"responses"`
	Calls         int   `json:"calls"`
	Attempts      int   `json:"attempts"`
	Measured      int   `json:"measured"`
	Failures      int   `json:"failures"`
	Latency       int64 `json:"avg_latency_ms"`
	InputTokens   int64 `json:"input_tokens"`
	OutputTokens  int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read"`
	CacheWrite    int64 `json:"cache_write"`
}
type JudgePeriod struct {
	Key string `json:"key"`
	UsageCounts
}
type JudgeUsage struct {
	UsageCounts
	Daily     []JudgePeriod `json:"daily"`
	Reviewers []JudgePeriod `json:"reviewers"`
}

func (s *AegissStore) ApprovalJudgeUsage(ctx context.Context) (JudgeUsage, error) {
	return s.JudgeUsageStats(ctx, 30, "")
}

// Totals include imported history. Only measured attempts contribute to latency and failure rate.
func (s *AegissStore) JudgeUsageStats(ctx context.Context, days int, reviewer string) (JudgeUsage, error) {
	out := JudgeUsage{Daily: []JudgePeriod{}, Reviewers: []JudgePeriod{}}
	rows, err := s.pool.QueryContext(ctx, `WITH stats AS (
 SELECT *, (created_at AT TIME ZONE 'UTC')::date AS day FROM public.approval_judge_attempts
 WHERE ($1='' OR reviewer=$1))
 SELECT grouping(day), grouping(reviewer),coalesce(to_char(day,'YYYY-MM-DD'),reviewer,''),
 count(distinct review_id),coalesce(sum(attempts),0),count(*) FILTER (WHERE status<>'legacy' AND phase<>'local'),count(*) FILTER (WHERE status='error' AND phase<>'local'),
 count(*) FILTER (WHERE phase='local' AND status='error'),count(*) FILTER (WHERE phase IN ('started','response')),count(*) FILTER (WHERE phase='response'),
 coalesce(round(avg(latency_ms) FILTER (WHERE phase<>'local')),0)::bigint,coalesce(sum(input_tokens),0),coalesce(sum(output_tokens),0),coalesce(sum(cache_read),0),coalesce(sum(cache_write),0)
 FROM stats GROUP BY GROUPING SETS((),(day),(reviewer))
 HAVING grouping(day)=1 OR day>=(now() AT TIME ZONE 'UTC')::date - ($2::integer-1) ORDER BY 3`, reviewer, days)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var day, group int
		var p JudgePeriod
		if err = rows.Scan(&day, &group, &p.Key, &p.Calls, &p.Attempts, &p.Measured, &p.Failures, &p.LocalFailures, &p.Started, &p.Responses, &p.Latency, &p.InputTokens, &p.OutputTokens, &p.CacheRead, &p.CacheWrite); err != nil {
			return out, err
		}
		switch {
		case day == 0:
			out.Daily = append(out.Daily, p)
		case group == 0:
			out.Reviewers = append(out.Reviewers, p)
		default:
			out.UsageCounts = p.UsageCounts
		}
	}
	return out, rows.Err()
}
