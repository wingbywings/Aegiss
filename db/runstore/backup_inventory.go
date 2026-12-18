package runstore

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

type BackupFile struct {
	ProjectID int64  `json:"project_id,string"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size_bytes"`
}

type BackupInventory struct {
	SchemaStatus
	ProjectID int64        `json:"project_id,string,omitempty"`
	Watermark string       `json:"watermark"`
	Files     []BackupFile `json:"files"`
}

// InspectBackupInventory reads committed file references without applying migrations.
// Zero identifies the entire instance, including every project's files.
func InspectBackupInventory(ctx context.Context, dsn string, project int64) (BackupInventory, error) {
	if project < 0 {
		return BackupInventory{}, errors.New("invalid inventory project ID")
	}
	pool, err := aegissPool(dsn)
	if err != nil {
		return BackupInventory{}, err
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return BackupInventory{}, err
	}
	defer tx.Rollback()
	inventory, err := backupInventoryTx(ctx, tx, project)
	if err != nil {
		return BackupInventory{}, err
	}
	return inventory, tx.Commit()
}

func backupInventoryTx(ctx context.Context, tx *sql.Tx, project int64) (BackupInventory, error) {
	inventory := BackupInventory{ProjectID: project, Files: []BackupFile{}}
	err := tx.QueryRowContext(ctx, `SELECT product, instance_id::text, (SELECT max(version) FROM public.schema_migrations),
        pg_current_snapshot()::text FROM public.system_meta WHERE singleton`).
		Scan(&inventory.Product, &inventory.InstanceID, &inventory.Version, &inventory.Watermark)
	if err != nil {
		return BackupInventory{}, err
	}
	if inventory.Product != "aegiss" || inventory.Version < 1 {
		return BackupInventory{}, errors.New("database has no compatible Aegiss identity")
	}
	if project > 0 {
		var found int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1`, project).Scan(&found); err != nil {
			return BackupInventory{}, fmt.Errorf("inventory project: %w", err)
		}
	}
	if err := inventory.collect(ctx, tx); err != nil {
		return BackupInventory{}, err
	}
	return inventory, nil
}

func (i *BackupInventory) collect(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT project_id, path, sha256, size_bytes, 0::bigint, 0::bigint
        FROM public.uploads WHERE $1::bigint=0 OR project_id=$1
        UNION ALL
        SELECT project_id, name, sha256, size_bytes, coalesce(storage_run_id,run_id), coalesce(storage_attempt_id,attempt_id)
        FROM public.run_artifacts WHERE $1::bigint=0 OR project_id=$1
        UNION ALL
        SELECT c.project_id, a.name, a.sha256, a.size_bytes, coalesce(a.storage_run,c.run_id), coalesce(a.storage_attempt,a.attempt_id)
        FROM public.run_checkpoints c CROSS JOIN LATERAL jsonb_to_recordset(c.manifest->'artifacts')
          AS a(name text, sha256 text, size_bytes bigint, storage_run bigint, storage_attempt bigint, attempt_id bigint)
        WHERE $1::bigint=0 OR c.project_id=$1
        UNION ALL
        SELECT e.project_id, substring(a.id from '^artifact:(.*)$'), a.sha256, a.size_bytes,
          coalesce(a.source_run_id,e.run_id), coalesce(a.source_attempt_id,a.attempt_id)
        FROM public.evidence_packages e CROSS JOIN LATERAL jsonb_to_recordset(nullif(e.evidence->'artifacts','null'::jsonb))
          AS a(id text, sha256 text, size_bytes bigint, source_run_id bigint, source_attempt_id bigint, attempt_id bigint)
        WHERE $1::bigint=0 OR e.project_id=$1`, i.ProjectID)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := make(map[string]BackupFile)
	for rows.Next() {
		var file BackupFile
		var run, attempt int64
		if err := rows.Scan(&file.ProjectID, &file.Path, &file.SHA256, &file.Size, &run, &attempt); err != nil {
			return err
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil || len(file.SHA256) != 64 || file.Size < 0 || file.ProjectID < 1 {
			return errors.New("invalid managed file receipt")
		}
		if run != 0 {
			if !backupFileName(file.Path) || run < 1 || attempt < 1 {
				return errors.New("invalid managed artifact reference")
			}
			file.Path = ArtifactPath(file.ProjectID, run, RunArtifact{Name: file.Path, AttemptID: attempt})
		} else {
			name, ok := strings.CutPrefix(file.Path, fmt.Sprintf("projects/%d/inputs/", file.ProjectID))
			if !ok || !backupFileName(name) {
				return errors.New("invalid managed upload reference")
			}
		}
		if previous, exists := seen[file.Path]; exists {
			if previous != file {
				return errors.New("conflicting receipts for a managed file")
			}
			continue
		}
		seen[file.Path] = file
		i.Files = append(i.Files, file)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.SortFunc(i.Files, func(a, b BackupFile) int { return strings.Compare(a.Path, b.Path) })
	return nil
}

func backupFileName(name string) bool {
	return name != "." && fs.ValidPath(name) && path.Base(name) == name && !strings.Contains(name, "\\")
}
