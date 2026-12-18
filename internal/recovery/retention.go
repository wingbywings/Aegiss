package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

type RetentionPlan struct {
	SHA256    string                `json:"sha256"`
	Attempts  []db.RetentionAttempt `json:"attempts"`
	Reclaimed int                   `json:"reclaimed"`
}

func Prune(ctx context.Context, dsn, directory string, project int64, age time.Duration, expected string) (RetentionPlan, error) {
	if project < 0 || age < 7*24*time.Hour {
		return RetentionPlan{}, errors.New("attempt retention requires at least seven days")
	}
	release, err := db.LockMaintenance(ctx, dsn, true)
	if err != nil {
		return RetentionPlan{}, err
	}
	defer release()
	inventory, candidates, err := db.ReadRetention(ctx, dsn, project, time.Now().Add(-age))
	if err != nil {
		return RetentionPlan{}, err
	}
	if err := execution.VerifyBackupInventory(ctx, directory, inventory); err != nil {
		return RetentionPlan{}, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return RetentionPlan{}, err
	}
	defer root.Close()
	plan := RetentionPlan{Attempts: []db.RetentionAttempt{}}
	for _, candidate := range candidates {
		present, err := managedDirectory(root, candidate.Path())
		if err != nil {
			return plan, err
		}
		if present || candidate.Staged {
			plan.Attempts = append(plan.Attempts, candidate)
		}
	}
	fingerprint, err := json.Marshal(struct {
		Instance string
		Project  int64
		Age      time.Duration
		Attempts []db.RetentionAttempt
	}{inventory.InstanceID, project, age, plan.Attempts})
	if err != nil {
		return plan, err
	}
	plan.SHA256 = fmt.Sprintf("%x", sha256.Sum256(fingerprint))
	if expected == "" {
		return plan, nil
	}
	if plan.SHA256 != expected {
		return plan, errors.New("retention plan changed; run preview again")
	}
	for _, candidate := range plan.Attempts {
		if err := reclaimAttempt(ctx, root, dsn, candidate); err != nil {
			return plan, err
		}
		plan.Reclaimed++
	}
	return plan, nil
}

func managedDirectory(root *os.Root, name string) (bool, error) {
	for p := name; p != "."; p = path.Dir(p) {
		info, err := root.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, errors.New("retention path is not a managed directory")
		}
	}
	return true, nil
}

func reclaimAttempt(ctx context.Context, root *os.Root, dsn string, item db.RetentionAttempt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.MkdirAll(".aegiss-retention", 0o700); err != nil {
		return err
	}
	old, err := managedDirectory(root, item.Path())
	if err != nil {
		return err
	}
	staged, err := managedDirectory(root, item.StagingPath())
	if err != nil {
		return err
	}
	if (old && staged) || (staged && !item.Staged) {
		return errors.New("retention staging path is already occupied")
	}
	if err := db.MarkRetainedCleanup(ctx, dsn, item, false); err != nil {
		return err
	}
	if old {
		if err := root.Rename(item.Path(), item.StagingPath()); err != nil {
			return err
		}
		if err := errors.Join(syncDirectory(path.Join(root.Name(), path.Dir(item.Path()))),
			syncDirectory(path.Join(root.Name(), path.Dir(item.StagingPath())))); err != nil {
			return err
		}
		staged = true
	}
	if staged {
		if err := root.RemoveAll(item.StagingPath()); err != nil {
			return err
		}
		if err := syncDirectory(path.Join(root.Name(), path.Dir(item.StagingPath()))); err != nil {
			return err
		}
	}
	return db.MarkRetainedCleanup(ctx, dsn, item, true)
}
