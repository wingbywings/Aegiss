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
	ArtifactID int64  `json:"artifact_id,omitempty"`
	Digest     string `json:"sha256,omitempty"`
	Path       string `json:"path"`
	Size       int    `json:"size"`
	Type       string `json:"type"`
	TextPath   string `json:"text_path,omitempty"`
	Warning    string `json:"warning,omitempty"`
}

type TaskFileBatch struct {
	Dependencies     []DependencyChoice
	Present          func(string) bool
	PresentIn        func(taskID int64, path string) bool
	Stage            func(path string, data []byte) error
	Files            []TaskFile
	Install          func(taskID int64) error
	InheritWorkspace func(sourceTaskID, targetTaskID int64) ([]string, error)
	Activity         Activity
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
	edit, err := es.store.ReviseExploration(ctx, es.expID, ExplorationEdit{Files: b})
	if errors.Is(err, ErrAegissStale) {
		return "", ErrTaskClosed
	}
	if err != nil {
		return "", err
	}
	return edit.Task.Status, nil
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
