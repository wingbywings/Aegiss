package recovery

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

const (
	archiveFormat   = "aegiss-recovery-v1"
	limitManifest   = 64 << 20
	limitTableBatch = 128 << 20
	preferredBatch  = 4 << 20
)

type Manifest struct {
	Format  string    `json:"format"`
	ID      string    `json:"backup_id"`
	Created time.Time `json:"created_at"`
	db.RecoveryCatalog
}

func Write(ctx context.Context, dsn, dataDir, destination string, project int64, recipient age.Recipient, id string) (Manifest, error) {
	if project < 0 || recipient == nil || id == "" {
		return Manifest{}, errors.New("invalid backup scope, recipient or identity")
	}
	release, err := db.LockMaintenance(ctx, dsn, true)
	if err != nil {
		return Manifest{}, err
	}
	defer release()
	parent := filepath.Dir(destination)
	tmp, err := os.CreateTemp(parent, ".aegiss-backup-*.partial")
	if err != nil {
		return Manifest{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	sealed, err := age.Encrypt(tmp, recipient)
	if err != nil {
		return Manifest{}, err
	}
	compressed := gzip.NewWriter(sealed)
	archive := tar.NewWriter(compressed)
	manifest := Manifest{Format: archiveFormat, ID: id, Created: time.Now().UTC()}
	err = db.ReadRecovery(ctx, dsn, project, func(catalog db.RecoveryCatalog, read func(string, func([]byte) error) error) error {
		manifest.RecoveryCatalog = catalog
		if err := execution.VerifyWorkspace(dataDir, manifest.InstanceID); err != nil {
			return err
		}
		root, err := os.OpenRoot(dataDir)
		if err != nil {
			return err
		}
		defer root.Close()
		raw, err := json.Marshal(manifest)
		if err != nil || len(raw) > limitManifest {
			return errors.New("backup manifest exceeds format limits")
		}
		if err := writeEntry(archive, "manifest.json", raw); err != nil {
			return err
		}
		for _, table := range manifest.Tables {
			if err := writeTable(archive, table, read); err != nil {
				return err
			}
		}
		for _, file := range manifest.Files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := archive.WriteHeader(&tar.Header{Name: "files/" + file.Path, Mode: 0o400, Size: file.Size}); err != nil {
				return err
			}
			if err := execution.CopyBackupFile(root, file, archive); err != nil {
				return fmt.Errorf("pack %s: %w", file.Path, err)
			}
		}
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	if err := errors.Join(archive.Close(), compressed.Close(), sealed.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return Manifest{}, err
	}
	if err := os.Link(tmp.Name(), destination); err != nil {
		return Manifest{}, fmt.Errorf("publish backup to an unused path: %w", err)
	}
	return manifest, syncDirectory(parent)
}

func writeEntry(archive *tar.Writer, name string, body []byte) error {
	if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o400, Size: int64(len(body))}); err != nil {
		return err
	}
	_, err := archive.Write(body)
	return err
}

func writeTable(archive *tar.Writer, table string, read func(string, func([]byte) error) error) error {
	var rows []json.RawMessage
	var bytes, batch int
	flush := func() error {
		if len(rows) == 0 {
			return nil
		}
		data, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		if len(data) > limitTableBatch {
			return errors.New("backup table batch exceeds format limits")
		}
		batch++
		rows, bytes = nil, 0
		return writeEntry(archive, fmt.Sprintf("db/%s/%d.json", table, batch), data)
	}
	if err := read(table, func(row []byte) error {
		if len(rows) > 0 && bytes+len(row) > preferredBatch {
			if err := flush(); err != nil {
				return err
			}
		}
		rows = append(rows, row)
		bytes += len(row) + 1
		return nil
	}); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	return writeEntry(archive, "db/"+table+"/end", nil)
}

func Restore(ctx context.Context, dsn, source, destination string, identities []age.Identity) (Manifest, error) {
	release, err := db.LockMaintenance(ctx, dsn, true)
	if err != nil {
		return Manifest{}, err
	}
	defer release()
	file, err := os.Open(source)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	plaintext, err := age.Decrypt(file, identities...)
	if err != nil {
		return Manifest{}, fmt.Errorf("decrypt recovery archive: %w", err)
	}
	stream := bufio.NewReader(plaintext)
	compressed, err := gzip.NewReader(stream)
	if err != nil {
		return Manifest{}, err
	}
	defer compressed.Close()
	compressed.Multistream(false)
	archive := tar.NewReader(compressed)
	var manifest Manifest
	if err := readManifest(archive, &manifest); err != nil {
		return Manifest{}, err
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, errors.New("restore data destination must be a new directory")
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".aegiss-restore-*")
	if err != nil {
		return Manifest{}, err
	}
	defer os.RemoveAll(stage)
	err = db.RestoreRecovery(ctx, dsn, manifest.RecoveryCatalog, manifest.ID, func(add func(string, []json.RawMessage) error) error {
		if err := readTables(archive, manifest.Tables, add); err != nil {
			return err
		}
		if err := extractFiles(ctx, archive, manifest, stage); err != nil {
			return err
		}
		return finishRead(archive, compressed, stream)
	}, func(inventory db.BackupInventory) error {
		if err := execution.BindRecoveredWorkspace(stage, inventory.InstanceID); err != nil {
			return err
		}
		if err := execution.VerifyBackupInventory(ctx, stage, inventory); err != nil {
			return err
		}
		if err := filepath.WalkDir(stage, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			return syncDirectory(name)
		}); err != nil {
			return err
		}
		return publishWorkspace(stage, destination)
	})
	return manifest, err
}

func readManifest(archive *tar.Reader, manifest *Manifest) error {
	entry, err := archive.Next()
	if err != nil || entry.Name != "manifest.json" || entry.Typeflag != tar.TypeReg || entry.Size > limitManifest {
		return errors.New("invalid recovery manifest entry")
	}
	decoder := json.NewDecoder(archive)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(manifest); err != nil {
		return err
	}
	if !errors.Is(decoder.Decode(new(any)), io.EOF) || manifest.Format != archiveFormat || manifest.ID == "" || len(manifest.ID) > 128 {
		return errors.New("invalid recovery archive identity or format")
	}
	return nil
}

func readTables(archive *tar.Reader, tables []string, add func(string, []json.RawMessage) error) error {
	for _, table := range tables {
		for batch := 1; ; batch++ {
			entry, err := archive.Next()
			if err != nil {
				return err
			}
			if entry.Typeflag != tar.TypeReg || entry.Size > limitTableBatch {
				return errors.New("invalid backup database batch")
			}
			if entry.Name == "db/"+table+"/end" && entry.Size == 0 {
				break
			}
			if entry.Name != fmt.Sprintf("db/%s/%d.json", table, batch) {
				return errors.New("backup database batches are out of order")
			}
			var rows []json.RawMessage
			dec := json.NewDecoder(archive)
			if err := dec.Decode(&rows); err != nil {
				return err
			}
			if !errors.Is(dec.Decode(new(any)), io.EOF) {
				return errors.New("backup database batch contains trailing data")
			}
			if err := add(table, rows); err != nil {
				return err
			}
		}
	}
	return nil
}

func extractFiles(ctx context.Context, archive *tar.Reader, manifest Manifest, directory string) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	previous := ""
	for _, expected := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !execution.ValidBackupPath(expected) || expected.Path <= previous ||
			(manifest.ProjectID != 0 && expected.ProjectID != manifest.ProjectID) {
			return errors.New("invalid or duplicate project file path in backup")
		}
		previous = expected.Path
		entry, err := archive.Next()
		if err != nil || entry.Name != "files/"+expected.Path || entry.Typeflag != tar.TypeReg || entry.Size != expected.Size {
			return errors.New("backup file entry differs from its manifest")
		}
		if err := root.MkdirAll(filepath.Dir(expected.Path), 0o700); err != nil {
			return err
		}
		file, err := root.OpenFile(expected.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
		if err != nil {
			return err
		}
		hash := sha256.New()
		size, err := io.Copy(io.MultiWriter(file, hash), archive)
		if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
			return err
		}
		if size != expected.Size || fmt.Sprintf("%x", hash.Sum(nil)) != expected.SHA256 {
			return errors.New("restored project file fails checksum")
		}
	}
	return nil
}

func finishRead(archive *tar.Reader, compressed, plaintext io.Reader) error {
	if _, err := archive.Next(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after archive files")
	}
	var extra [1]byte
	for _, stream := range []io.Reader{compressed, plaintext} {
		if _, err := io.ReadFull(stream, extra[:]); !errors.Is(err, io.EOF) {
			return errors.New("archive has trailing data or failed authentication")
		}
	}
	return nil
}

func publishWorkspace(stage, destination string) error {
	if err := os.Mkdir(destination, 0o700); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(destination)
		}
	}()
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.Rename(filepath.Join(stage, entry.Name()), filepath.Join(destination, entry.Name())); err != nil {
			return err
		}
	}
	if err := errors.Join(syncDirectory(destination), syncDirectory(filepath.Dir(destination))); err != nil {
		return err
	}
	done = true
	return nil
}

func syncDirectory(dir string) error {
	fd, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(fd.Sync(), fd.Close())
}

func ReadIdentity(filename string) ([]age.Identity, error) {
	if strings.TrimSpace(filename) == "" {
		return nil, errors.New("specify the backup identity file")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return age.ParseIdentities(io.LimitReader(file, 64<<10))
}
