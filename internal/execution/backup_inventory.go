package execution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func VerifyBackupInventory(ctx context.Context, dataDir string, inventory db.BackupInventory) error {
	if err := VerifyWorkspace(dataDir, inventory.InstanceID); err != nil {
		return err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, reference := range inventory.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if inventory.ProjectID != 0 && reference.ProjectID != inventory.ProjectID {
			return errors.New("managed file is outside the inventory project")
		}
		if err := CopyBackupFile(root, reference, io.Discard); err != nil {
			return fmt.Errorf("%s: %w", reference.Path, err)
		}
	}
	return nil
}

func ValidBackupPath(reference db.BackupFile) bool {
	return reference.ProjectID > 0 && strings.HasPrefix(reference.Path, fmt.Sprintf("projects/%d/", reference.ProjectID)) &&
		fs.ValidPath(reference.Path) && !strings.Contains(reference.Path, "\\") && reference.Size >= 0
}

func CopyBackupFile(root *os.Root, reference db.BackupFile, dst io.Writer) error {
	// A managed reference must remain entirely inside the Aegiss workspace.
	if !ValidBackupPath(reference) {
		return errors.New("invalid managed file path")
	}
	for current := path.Dir(reference.Path); current != "."; current = path.Dir(current) {
		info, err := root.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("managed parent must be a directory")
		}
	}
	info, err := root.Lstat(reference.Path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != reference.Size {
		return errors.New("managed file type or size differs from receipt")
	}
	file, err := root.Open(reference.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) || opened.Size() != reference.Size {
		return errors.New("managed file changed while opening it")
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(hash, dst), io.LimitReader(file, reference.Size))
	if err != nil {
		return err
	}
	var extra [1]byte
	if _, err := io.ReadFull(file, extra[:]); !errors.Is(err, io.EOF) || n != reference.Size || hex.EncodeToString(hash.Sum(nil)) != reference.SHA256 {
		return errors.New("managed file bytes differ from receipt")
	}
	return nil
}
