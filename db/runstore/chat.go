package runstore

import (
	"context"
	"encoding/json"
)

// History is opt-in and separate from tasks, memory recall and agent messages.
func (s *AegissStore) ProjectDiscussion(ctx context.Context, project int64) (json.RawMessage, error) {
	var data json.RawMessage
	err := s.pool.QueryRowContext(ctx, `SELECT chat_history FROM public.projects WHERE id=$1`, project).Scan(&data)
	return data, err
}

func (s *AegissStore) UpdateDiscussion(ctx context.Context, project int64, pair json.RawMessage) error {
	if len(pair) == 0 {
		_, err := s.pool.ExecContext(ctx, `UPDATE public.projects SET chat_history='[]' WHERE id=$1`, project)
		return err
	}
	_, err := s.pool.ExecContext(ctx, `UPDATE public.projects SET chat_history=(SELECT jsonb_agg(entry ORDER BY n) FROM (
 SELECT entry,n FROM jsonb_array_elements(chat_history || $2::jsonb) WITH ORDINALITY AS h(entry,n)
 ORDER BY n DESC LIMIT 60) recent) WHERE id=$1`, project, pair)
	return err
}
