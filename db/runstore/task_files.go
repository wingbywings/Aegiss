package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// TaskFile describes a task-local input. Only metadata goes into the activity
// stream and model context. The original and extracted text stay in the workspace.
type TaskFile struct {
	Path     string `json:"path"`
	Size     int    `json:"size"`
	Type     string `json:"type"`
	TextPath string `json:"text_path,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

type TaskFileBatch struct {
	Files    []TaskFile
	Install  func(taskID int64) error
	Activity Activity
}

var ErrTaskClosed = errors.New("task no longer accepts attachments")

func (b *TaskFileBatch) install(ctx context.Context, tx *sql.Tx, id int64) error {
	raw, err := json.Marshal(b.Files)
	if err != nil {
		return err
	}
	names := make([]string, len(b.Files))
	for i, f := range b.Files {
		names[i] = f.Path
	}
	b.Activity = Activity{ExplorationID: id, Worker: "human", Kind: "attachments", Summary: strings.Join(names, ", "), Detail: string(raw)}
	if err = tx.QueryRowContext(ctx, `INSERT INTO public.task_activities(exploration_id,worker,kind,summary,detail)
 VALUES ($1,'human','attachments',$2,$3) RETURNING id,created_at`, id, b.Activity.Summary, b.Activity.Detail).Scan(&b.Activity.ID, &b.Activity.CreatedAt); err != nil {
		return err
	}
	return b.Install(id)
}

func (es *ExplorationStore) AppendFiles(ctx context.Context, b *TaskFileBatch) (string, error) {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM public.explorations WHERE id=$1 FOR UPDATE`, es.expID).Scan(&status); err != nil {
		return "", err
	}
	if status != "open" && status != "paused" {
		return "", ErrTaskClosed
	}
	if err := b.install(ctx, tx, es.expID); err != nil {
		return "", err
	}
	return status, tx.Commit()
}

// RecentFiles is bounded independently of normal trace volume, and survives
// a pause/restart. Entries are historical, since workspace files can be edited.
func (es *ExplorationStore) RecentFiles(ctx context.Context) ([]TaskFile, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT detail FROM public.task_activities
 WHERE exploration_id=$1 AND worker='human' AND kind='attachments' ORDER BY id DESC LIMIT 16`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []TaskFile
	for rows.Next() {
		var raw []byte
		var batch []TaskFile
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &batch); err != nil {
			return nil, err
		}
		files = append(files, batch...)
		if len(files) >= 32 {
			return files[:32], nil
		}
	}
	return files, rows.Err()
}
