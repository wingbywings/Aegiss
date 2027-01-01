// Package domaintransfer implements the portable, encrypted domain file format.
// Only digest names are ever written while decoding an untrusted package.
package domaintransfer

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/wingbywings/Aegiss/internal/artifactgit"
	"github.com/wingbywings/Aegiss/internal/credential"
)

const (
	legacyFormat       = "aegiss.domain.transfer.v1"
	Format             = "aegiss.domain.transfer.v2"
	MaxBytes     int64 = 128 << 30
	MaxEntries         = 200000
	MaxManifest        = 128 << 20
	MaxSnapshot        = 32 << 20
)

var ErrInvalid = errors.New("invalid domain package")
var ErrLimit = errors.New("domain package exceeds limits")
var ErrChanged = errors.New("workspace changed during transfer")
var ErrSensitive = errors.New("protected file")
var ErrSpace = errors.New("insufficient transfer space")
var ErrBusy = errors.New("domain has active work")

type Row = map[string]any
type Pin struct {
	Scope string `json:"scope"`
	Owner int64  `json:"owner"`
	Path  string `json:"path"`
}
type File struct {
	Pin
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}
type Manifest struct {
	Format   string
	Project  int64
	Name     string
	Rows     map[string][]Row
	Pins     []Pin
	Files    []File
	Warnings map[string]int
}

// A task's mode and a trigger's mode are independent. Both are configuration,
// never an instruction to resume execution or enable a trigger.
func (m *Manifest) ValidTaskModes() bool {
	for _, task := range m.Rows["explorations"] {
		turbo, hasTurbo := task["turbo_mode"].(bool)
		restricted, hasRestricted := task["restricted_writes"].(bool)
		if !hasTurbo || !hasRestricted || (turbo && restricted) {
			return false
		}
	}
	for _, table := range []string{"workbench_triggers", "research_fires"} {
		for _, row := range m.Rows[table] {
			if snapshot := row["frozen_input"]; snapshot != nil {
				flags, ok := snapshot.(Row)
				if !ok {
					return false
				}
				for key, value := range flags {
					if _, ok := value.(bool); !ok || (key != "turbo_mode" && key != "restricted_writes") {
						return false
					}
				}
			}
			cfg, _ := row["config"].(Row)
			if raw, exists := cfg["turbo_mode"]; exists {
				if _, ok := raw.(bool); !ok {
					return false
				}
			}
		}
	}
	return true
}

// v1 contained no task mode. Never infer permissions from an independent
// trigger or from historical executions. Preserve the v1 import defaults.
func (m *Manifest) upgradeLegacyModes() error {
	delete(m.Warnings, "legacy_task_mode")
	if m.Format != legacyFormat {
		return nil
	}
	for _, task := range m.Rows["explorations"] {
		if task == nil {
			return ErrInvalid
		}
		task["turbo_mode"], task["restricted_writes"] = false, true
		m.Warn("legacy_task_mode")
	}
	for _, table := range []string{"workbench_triggers", "research_fires"} {
		for _, row := range m.Rows[table] {
			cfg, _ := row["config"].(Row)
			delete(cfg, "turbo_mode")
			delete(row, "frozen_input")
		}
	}
	m.Format = Format
	return nil
}

func (m *Manifest) Warn(code string) {
	if m.Warnings == nil {
		m.Warnings = map[string]int{}
	}
	m.Warnings[code]++
}
func ID(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0
		}
		return i
	case int64:
		return n
	}
	return 0
}
func Text(v any) string { s, _ := v.(string); return s }
func SafePath(name string) bool {
	if name == "." || len(name) > 4096 || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00\r\n") {
		return false
	}
	for _, s := range strings.Split(name, "/") {
		switch strings.ToLower(s) {
		case ".git", ".ssh", ".gnupg", ".aws", ".aegiss-instance":
			return false
		}
	}
	return artifactgit.Exclusion("", name, "", nil) == ""
}
func (p Pin) Valid() bool {
	return p.Owner > 0 && (p.Scope == "project" || p.Scope == "exploration" || p.Scope == "conversation") && SafePath(p.Path)
}

// Scan in bounded, overlapping windows so keys split across buffers are detected.
// Only the exact bytes inspected here can be admitted by Writer.Add.
func Inspect(ctx context.Context, r io.Reader, size int64, redact func(string) string) (string, error) {
	if size < 0 || size > MaxBytes {
		return "", ErrLimit
	}
	h := sha256.New()
	const overlap = credential.MaxRedactionVariant
	buf := make([]byte, min(size, (1<<20)+overlap))
	prev := 0
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n := int(min(size, 1<<20))
		if _, err := io.ReadFull(r, buf[prev:prev+n]); err != nil {
			return "", err
		}
		h.Write(buf[prev : prev+n])
		block := buf[:prev+n]
		// Sparse datasets often contain zero-filled extents. These cannot
		// match a text marker, but still pass through credential redaction.
		if bytes.Count(block, []byte{0}) != len(block) && artifactgit.SensitiveContent(block) {
			return "", ErrSensitive
		}
		if redact != nil {
			s := string(block)
			if redact(s) != s {
				return "", ErrSensitive
			}
		}
		size -= int64(n)
		prev = copy(buf, block[max(0, len(block)-overlap):])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// An age stream contains gzip-compressed frames. Nonempty digests identify
// deduplicated blobs, followed by a zero digest and the final JSON manifest.
type Writer struct {
	ctx   context.Context
	out   io.Writer
	file  io.Writer
	sizes map[string]int64
	total int64
}

func Write(ctx context.Context, dst io.Writer, recipient age.Recipient, build func(*Writer) (*Manifest, error)) error {
	enc, err := age.Encrypt(dst, recipient)
	if err != nil {
		return err
	}
	z := gzip.NewWriter(enc)
	w := &Writer{ctx: ctx, out: z, file: dst, sizes: map[string]int64{}}
	m, err := build(w)
	if err != nil {
		return err
	}
	m.Format = Format
	if !m.ValidTaskModes() {
		return ErrInvalid
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(raw) > MaxManifest || len(m.Files) > MaxEntries {
		return ErrLimit
	}
	if err = w.header(make([]byte, 32), int64(len(raw))); err != nil {
		return err
	}
	if _, err = z.Write(raw); err != nil {
		return err
	}
	return errors.Join(z.Close(), enc.Close())
}
func (w *Writer) header(hash []byte, size int64) error {
	if _, err := w.out.Write(hash); err != nil {
		return err
	}
	return binary.Write(w.out, binary.BigEndian, uint64(size))
}
func (w *Writer) Add(digest string, size int64, src io.Reader) error {
	sum, err := hex.DecodeString(digest)
	if err != nil || len(sum) != 32 || size < 0 {
		return ErrInvalid
	}
	if prior, ok := w.sizes[digest]; ok {
		if prior != size {
			return ErrInvalid
		}
		return nil
	}
	if f, ok := w.file.(*os.File); ok {
		if err := CheckSpace(filepath.Dir(f.Name()), size); err != nil {
			return err
		}
	}
	if len(w.sizes) >= MaxEntries || size > MaxBytes-w.total {
		return ErrLimit
	}
	if err = w.header(sum, size); err != nil {
		return err
	}
	if err = copyVerified(w.ctx, w.out, src, size, digest); err != nil {
		return err
	}
	w.sizes[digest] = size
	w.total += size
	return nil
}
func copyVerified(ctx context.Context, out io.Writer, in io.Reader, size int64, digest string) error {
	h := sha256.New()
	dst := io.MultiWriter(out, h)
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyN(dst, in, min(size, 1<<20))
		if err != nil {
			return err
		}
		size -= n
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return ErrChanged
	}
	return nil
}
func Read(ctx context.Context, src io.Reader, identity age.Identity, dir string) (*Manifest, error) {
	plain, err := age.Decrypt(src, identity)
	if err != nil {
		return nil, ErrInvalid
	}
	z, err := gzip.NewReader(plain)
	if err != nil {
		return nil, ErrInvalid
	}
	defer z.Close()
	sizes := map[string]int64{}
	var total int64
	for {
		var hash [32]byte
		var size int64
		if _, err = io.ReadFull(z, hash[:]); err != nil || binary.Read(z, binary.BigEndian, &size) != nil || size < 0 {
			return nil, ErrInvalid
		}
		if hash == [32]byte{} {
			if size > MaxManifest {
				return nil, ErrLimit
			}
			raw := make([]byte, size)
			if _, err = io.ReadFull(z, raw); err != nil {
				return nil, ErrInvalid
			}
			if n, err := io.CopyN(io.Discard, z, 1); n != 0 || err != io.EOF {
				return nil, ErrInvalid
			}
			var m Manifest
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			dec.DisallowUnknownFields()
			if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF || m.Project <= 0 || len(m.Files) > MaxEntries || len(m.Pins) > 4096 {
				return nil, ErrInvalid
			}
			if m.upgradeLegacyModes() != nil || m.Format != Format || !m.ValidTaskModes() {
				return nil, ErrInvalid
			}
			used := map[string]bool{}
			seen := map[Pin]bool{}
			var expanded int64
			for _, f := range m.Files {
				n, ok := sizes[f.Digest]
				if !ok || n != f.Size || !f.Valid() || seen[f.Pin] {
					return nil, ErrInvalid
				}
				if expanded > MaxBytes-n {
					return nil, ErrLimit
				}
				expanded += n
				seen[f.Pin] = true
				used[f.Digest] = true
			}
			for _, table := range []string{"domain_artifacts", "exploration_deliveries"} {
				for _, row := range m.Rows[table] {
					digest := Text(row["digest"])
					n, ok := sizes[digest]
					if !ok || n > MaxSnapshot {
						return nil, ErrInvalid
					}
					if expanded > MaxBytes-n {
						return nil, ErrLimit
					}
					expanded += n
					used[digest] = true
				}
			}
			if len(used) != len(sizes) {
				return nil, ErrInvalid
			}
			if err = CheckSpace(dir, expanded); err != nil {
				return nil, err
			}
			return &m, nil
		}
		if size > MaxBytes-total || len(sizes) >= MaxEntries {
			return nil, ErrLimit
		}
		digest := hex.EncodeToString(hash[:])
		if _, ok := sizes[digest]; ok {
			return nil, ErrInvalid
		}
		if err = CheckSpace(dir, size); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(filepath.Join(dir, digest), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		actual, scanErr := Inspect(ctx, io.TeeReader(z, file), size, nil)
		if err = errors.Join(scanErr, file.Close()); err != nil {
			return nil, err
		}
		if actual != digest {
			return nil, ErrInvalid
		}
		sizes[digest] = size
		total += size
	}
}
func Blob(dir string, digest string) ([]byte, error) {
	hash, err := hex.DecodeString(digest)
	if err != nil || len(hash) != 32 {
		return nil, ErrInvalid
	}
	f, err := os.Open(filepath.Join(dir, digest))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxSnapshot+1))
	if err != nil || len(b) > MaxSnapshot || fmt.Sprintf("%x", sha256.Sum256(b)) != digest {
		return nil, ErrInvalid
	}
	return b, nil
}
