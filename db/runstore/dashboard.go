package runstore

import "context"

type TaskActivity struct {
	Project int64  `json:"project_id,string"`
	Run     int64  `json:"run_id,string"`
	Goal    string `json:"goal"`
	State   string `json:"state"`
	Round   int    `json:"round"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
}

// Owner-only summary. Use the pinned goal, not the editable task head.
func (s *AegissStore) RecentTasks(ctx context.Context) ([]TaskActivity, error) {
	rows, err := s.pool.QueryContext(ctx, `WITH latest AS (
 SELECT DISTINCT ON (project_id,task_id) project_id,task_id,id,task_revision,state,plan_round
 FROM public.runs ORDER BY project_id,task_id,id DESC
 ), recent AS (
 SELECT l.* FROM latest l ORDER BY state IN ('completed','cancelled','failed'),id DESC LIMIT 40
 )
 SELECT r.project_id,r.id, left(coalesce(t.definition->>'goal',''),200),r.state,r.plan_round,
 count(s.step_key) FILTER(WHERE s.state='succeeded'),count(s.step_key)
 FROM recent r JOIN public.task_revisions t ON (t.project_id,t.task_id,t.revision)=(r.project_id,r.task_id,r.task_revision)
 LEFT JOIN public.run_steps s ON s.project_id=r.project_id AND s.run_id=r.id AND NOT s.retired
 GROUP BY r.project_id,r.id,t.definition->>'goal',r.state,r.plan_round
 ORDER BY r.state IN ('completed','cancelled','failed'),r.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TaskActivity{}
	for rows.Next() {
		var item TaskActivity
		if err := rows.Scan(&item.Project, &item.Run, &item.Goal, &item.State, &item.Round, &item.Done, &item.Total); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
