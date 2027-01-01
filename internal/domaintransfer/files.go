package domaintransfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Scope roots are chosen by the server, never by a path from the package.
type Owner struct {
	Scope string
	ID    int64
}

func (p Pin) OwnerKey() Owner { return Owner{p.Scope, p.Owner} }
func (m *Manifest) Owners() map[Owner]bool {
	out := map[Owner]bool{{"project", m.Project}: true}
	for table, scope := range map[string]string{"explorations": "exploration", "conversations": "conversation"} {
		for _, row := range m.Rows[table] {
			out[Owner{scope, ID(row["id"])}] = true
		}
	}
	return out
}
func (o Owner) Root(sandbox bool) string {
	switch o.Scope {
	case "exploration":
		if sandbox {
			return fmt.Sprintf("tasks/%d", o.ID)
		}
		return fmt.Sprintf("explorations/%d", o.ID)
	case "conversation":
		return fmt.Sprintf("sessions/conv-%d", o.ID)
	case "project":
		return fmt.Sprintf("projects/%d/workspace", o.ID)
	}
	panic("unknown owner")
}

type Selection struct {
	Required  map[Pin]bool // true when the archived copy can restore a missing path
	Blocked   map[Pin]bool
	Forbidden map[string]bool
}

func NewSelection() *Selection { return &Selection{map[Pin]bool{}, map[Pin]bool{}, map[string]bool{}} }

func checkParents(root *os.Root, rel string) error {
	for item := path.Dir(rel); item != "."; item = path.Dir(item) {
		st, err := root.Lstat(item)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return ErrInvalid
		}
	}
	return nil
}
func internal(rel string) bool {
	for _, v := range strings.Split(rel, "/") {
		switch v {
		case "node_modules", ".tmp", ".tool-out", ".cache", "__pycache__", ".venv", "venv", ".pytest_cache", ".mypy_cache", ".ruff_cache":
			return true
		}
	}
	return false
}
func (s *Selection) Pack(ctx context.Context, m *Manifest, dir string, sandbox bool, redact func(string) string, w *Writer) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	owners := m.Owners()
	pins := map[Pin]bool{}
	for _, p := range m.Pins {
		if !owners[p.OwnerKey()] || !p.Valid() {
			m.Warn("missing_selection")
			continue
		}
		pins[p] = false
	}
	// Descend only through paths that can contain a pin or a required file.
	ancestors := map[Pin]bool{}
	mark := func(p Pin) {
		if !p.Valid() {
			return
		}
		for name := path.Dir(p.Path); ; name = path.Dir(name) {
			key := Pin{p.Scope, p.Owner, name}
			if ancestors[key] {
				break
			}
			ancestors[key] = true
			if name == "." {
				break
			}
		}
	}
	for p := range pins {
		mark(p)
	}
	for p := range s.Required {
		mark(p)
	}
	var expanded int64
	// Visit only referenced roots. A file under a pinned directory is explicit
	// even when it is normally treated as a cache.
	for o := range owners {
		if o.Scope != "project" && !ancestors[Pin{o.Scope, o.ID, "."}] {
			continue
		}
		prefix := o.Root(sandbox)
		if err := checkParents(root, prefix+"/file"); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		sub, err := root.OpenRoot(prefix)
		if err != nil {
			return err
		}
		err = fs.WalkDir(sub.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err = ctx.Err(); err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			p := Pin{o.Scope, o.ID, rel}
			_, required := s.Required[p]
			explicit := required
			for v := rel; v != "."; v = path.Dir(v) {
				key := Pin{o.Scope, o.ID, v}
				if _, ok := pins[key]; ok {
					explicit = true
					if !d.IsDir() {
						pins[key] = true
					}
				}
			}
			if d.IsDir() {
				if !p.Valid() || s.Blocked[p] {
					m.Warn("protected")
					return fs.SkipDir
				}
				if !explicit && !ancestors[p] && (o.Scope != "project" || internal(rel)) {
					return fs.SkipDir
				}
				return nil
			}
			if !explicit && (o.Scope != "project" || internal(rel)) {
				return nil
			}
			delete(s.Required, p)
			if !p.Valid() || s.Blocked[p] || !d.Type().IsRegular() || redact(rel) != rel {
				m.Warn("protected")
				return nil
			}
			if err = checkParents(sub, rel); err != nil {
				return err
			}
			info, err := sub.Lstat(rel)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || linked(info) {
				m.Warn("protected")
				return nil
			}
			f, err := sub.Open(rel)
			if err != nil {
				return err
			}
			defer f.Close()
			before, err := f.Stat()
			if err != nil || !os.SameFile(info, before) {
				return ErrChanged
			}
			digest, err := Inspect(ctx, f, before.Size(), redact)
			if errors.Is(err, ErrSensitive) || s.Forbidden[digest] {
				m.Warn("protected")
				return nil
			}
			if err != nil {
				return err
			}
			if len(m.Files) >= MaxEntries || before.Size() > MaxBytes-expanded {
				return ErrLimit
			}
			expanded += before.Size()
			if _, err = f.Seek(0, 0); err != nil {
				return err
			}
			if err = w.Add(digest, before.Size(), f); err != nil {
				return err
			}
			after, err := sub.Lstat(rel)
			if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				return ErrChanged
			}
			m.Files = append(m.Files, File{p, digest, before.Size()})
			return nil
		})
		sub.Close()
		if err != nil {
			return err
		}
	}
	for _, ok := range pins {
		if !ok {
			m.Warn("missing_selection")
		}
	}
	for _, recoverable := range s.Required {
		if !recoverable {
			m.Warn("missing_required")
		}
	}
	return nil
}

// Stage independent copies; two paths with the same digest must remain editable
// independently. Nothing is visible in a workspace until Publish.
func (m *Manifest) Stage(ctx context.Context, dir string) error {
	owners := m.Owners()
	for _, p := range m.Pins {
		if !p.Valid() || !owners[p.OwnerKey()] {
			return ErrInvalid
		}
	}
	for _, file := range m.Files {
		if !owners[file.OwnerKey()] || !file.Valid() {
			return ErrInvalid
		}
		dest := filepath.Join(dir, "stage", file.OwnerKey().Root(false), filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := stageFile(ctx, dir, dest, file); err != nil {
			return err
		}
	}
	return nil
}
func stageFile(ctx context.Context, dir, dest string, file File) error {
	src, err := os.Open(filepath.Join(dir, file.Digest))
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return errors.Join(copyVerified(ctx, dst, src, file.Size, file.Digest), dst.Close())
}

// Publish moves only newly allocated workspace directories. Undo runs on a
// failed DB transaction and never removes unrelated files.
func (m *Manifest) Publish(data, dir string, sandbox bool, ids map[Owner]int64) (func(), error) {
	moved := map[string]string{}
	undo := func() {
		for dst, src := range moved {
			_ = os.Rename(dst, src)
		}
	}
	root, err := os.OpenRoot(data)
	if err != nil {
		return undo, err
	}
	defer root.Close()
	for old := range m.Owners() {
		id := ids[old]
		if id <= 0 {
			return undo, ErrInvalid
		}
		src := filepath.Join(dir, "stage", old.Root(false))
		if _, err = os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return undo, err
		}
		rel := Owner{old.Scope, id}.Root(sandbox)
		if err = root.MkdirAll(path.Dir(rel), 0700); err != nil {
			return undo, err
		}
		if err = checkParents(root, rel); err != nil {
			return undo, err
		}
		if _, err = root.Lstat(rel); !errors.Is(err, fs.ErrNotExist) {
			return undo, ErrInvalid
		}
		dst := filepath.Join(data, rel)
		if err = os.Rename(src, dst); err != nil {
			return undo, err
		}
		moved[dst] = src
	}
	return undo, nil
}
