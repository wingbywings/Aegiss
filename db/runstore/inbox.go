package runstore

import (
	"context"
	"time"
)

type InboxItem struct {
	ID      int64      `json:"id,string"`
	Project int64      `json:"project_id,string"`
	Run     int64      `json:"run_id,string"`
	Event   int64      `json:"event_id,string"`
	Kind    string     `json:"kind"`
	ReadAt  *time.Time `json:"read_at,omitempty"`
	Created time.Time  `json:"created_at"`
}

const inboxFields = "id,project_id,run_id,event_id,kind,read_at,created_at"

func scanInbox(row aegissScanner) (InboxItem, error) {
	var i InboxItem
	err := row.Scan(&i.ID, &i.Project, &i.Run, &i.Event, &i.Kind, &i.ReadAt, &i.Created)
	return i, err
}

func (s *AegissStore) ListInbox(ctx context.Context, project, after int64, unread bool, limit int) ([]InboxItem, error) {
	if project > 0 {
		if _, err := s.GetProject(ctx, project); err != nil {
			return nil, err
		}
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+inboxFields+` FROM public.inbox_items
		WHERE ($1=0 OR project_id=$1) AND id>$2 AND (NOT $3 OR read_at IS NULL) ORDER BY id LIMIT $4`, project, after, unread, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []InboxItem{}
	for rows.Next() {
		item, err := scanInbox(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) ReadInbox(ctx context.Context, project, id int64) (InboxItem, error) {
	return scanInbox(s.pool.QueryRowContext(ctx, `UPDATE public.inbox_items SET read_at=coalesce(read_at,clock_timestamp())
		WHERE project_id=$1 AND id=$2 RETURNING `+inboxFields, project, id))
}
