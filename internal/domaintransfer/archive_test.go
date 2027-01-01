package domaintransfer

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func TestDomainTransferProtection(t *testing.T) {
	for _, p := range []string{"../outside", "/absolute", "key.pem", ".ssh/test", ".git/config", "test/.env.local", "a\\b", "C:/test", "key.bgwkey"} {
		if SafePath(p) {
			t.Fatal("allowed unsafe path", p)
		}
	}
	for _, token := range []string{"BGWKEY", "api_key=abc", "test-test-value"} {
		text := strings.Repeat("x", (1<<20)-3) + token
		_, err := Inspect(t.Context(), strings.NewReader(text), int64(len(text)), func(s string) string { return strings.ReplaceAll(s, "test-test-value", "*") })
		if !errors.Is(err, ErrSensitive) {
			t.Fatal("missed split sensitive value", err)
		}
	}
}
func TestDomainTransferIntegrity(t *testing.T) {
	key, err := age.GenerateX25519Identity()
	must(t, err)
	other, err := age.GenerateX25519Identity()
	must(t, err)
	var out bytes.Buffer
	const v = "retained"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(v)))
	must(t, Write(t.Context(), &out, key.Recipient(), func(w *Writer) (*Manifest, error) {
		if err := w.Add(digest, int64(len(v)), strings.NewReader(v)); err != nil {
			return nil, err
		}
		m := &Manifest{Project: 1, Files: []File{{Pin{"project", 1, "a"}, digest, int64(len(v))}, {Pin{"project", 1, "b"}, digest, int64(len(v))}}}
		return m, w.Add(digest, int64(len(v)), strings.NewReader(""))
	}))
	raw := out.Bytes()
	if _, err := Read(t.Context(), bytes.NewReader(raw), other, t.TempDir()); err == nil {
		t.Fatal("accepted wrong key")
	}
	if _, err := Read(t.Context(), bytes.NewReader(raw[:len(raw)-1]), key, t.TempDir()); err == nil {
		t.Fatal("accepted truncated ciphertext")
	}
	corrupt := bytes.Clone(raw)
	corrupt[len(corrupt)-7] ^= 1
	if _, err := Read(t.Context(), bytes.NewReader(corrupt), key, t.TempDir()); err == nil {
		t.Fatal("accepted corrupt ciphertext")
	}
	dir := t.TempDir()
	m, err := Read(t.Context(), bytes.NewReader(raw), key, dir)
	must(t, err)
	must(t, m.Stage(t.Context(), dir))
	a := filepath.Join(dir, "stage", "projects", "1", "workspace", "a")
	must(t, os.WriteFile(a, []byte("updated"), 0600))
	b, err := os.ReadFile(filepath.Join(filepath.Dir(a), "b"))
	must(t, err)
	if string(b) != v {
		t.Fatal("copies not independent")
	}
}
func TestDomainTransferLargeSelection(t *testing.T) {
	if testing.Short() {
		t.Skip("large workspace file")
	}
	size := int64(33 << 20)
	stress := os.Getenv("AEGISS_TRANSFER_STRESS") == "1"
	if stress {
		size = 1536 << 20
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "tasks", "1")
	must(t, os.MkdirAll(folder, 0700))
	f, err := os.Create(filepath.Join(folder, "data.bin"))
	must(t, err)
	must(t, f.Truncate(size))
	_, err = f.WriteAt([]byte("dataset"), size-7)
	must(t, err)
	if stress {
		// 30,000 loose files and 12 GiB of unreferenced sparse data.
		loose := filepath.Join(folder, "unselected")
		must(t, os.Mkdir(loose, 0700))
		for i := 0; i < 30000; i++ {
			tmp, err := os.Create(filepath.Join(loose, fmt.Sprint(i)))
			must(t, err)
			if i < 8 {
				must(t, tmp.Truncate(size))
			}
			must(t, tmp.Close())
		}
	}
	must(t, f.Close())
	must(t, os.WriteFile(filepath.Join(folder, "extra.py"), []byte("ignore"), 0600))
	must(t, os.Symlink("../outside", filepath.Join(folder, "alias")))
	key, err := age.GenerateX25519Identity()
	must(t, err)
	out, err := os.CreateTemp(t.TempDir(), "cipher")
	must(t, err)
	defer out.Close()
	m := &Manifest{Project: 2, Rows: map[string][]Row{"explorations": {{"id": int64(1), "turbo_mode": false, "restricted_writes": false}}}, Pins: []Pin{{"exploration", 1, "data.bin"}, {"exploration", 1, "alias"}}}
	must(t, Write(t.Context(), out, key.Recipient(), func(w *Writer) (*Manifest, error) {
		selection := NewSelection()
		if stress {
			m.Pins = append(m.Pins, Pin{"exploration", 1, "explicit"})
			must(t, os.WriteFile(filepath.Join(folder, "explicit"), []byte("retain"), 0600))
			selection.Required[m.Pins[0]] = false
			m.Pins = m.Pins[1:]
		}
		return m, selection.Pack(t.Context(), m, dir, true, func(s string) string { return s }, w)
	}))
	_, err = out.Seek(0, io.SeekStart)
	must(t, err)
	stage := t.TempDir()
	read, err := Read(t.Context(), out, key, stage)
	must(t, err)
	must(t, read.Stage(t.Context(), stage))
	expected := 1
	if stress {
		expected = 2
	}
	if len(read.Files) != expected || read.Files[0].Size != size || read.Warnings["protected"] != 1 {
		t.Fatal(read.Files, read.Warnings)
	}
}

func TestDomainTransferModeCompatibility(t *testing.T) {
	key, err := age.GenerateX25519Identity()
	must(t, err)
	// Encode a manifest directly to exercise the decoder with old or invalid data.
	read := func(format string, task Row) (*Manifest, error) {
		t.Helper()
		var buf bytes.Buffer
		enc, err := age.Encrypt(&buf, key.Recipient())
		must(t, err)
		z := gzip.NewWriter(enc)
		raw, err := json.Marshal(Manifest{Project: 1, Format: format, Rows: map[string][]Row{
			"explorations":       {task},
			"workbench_triggers": {{"config": Row{"turbo_mode": true}}},
		}})
		must(t, err)
		must(t, binary.Write(z, binary.BigEndian, [32]byte{}))
		must(t, binary.Write(z, binary.BigEndian, uint64(len(raw))))
		_, err = z.Write(raw)
		must(t, err)
		must(t, z.Close())
		must(t, enc.Close())
		return Read(t.Context(), &buf, key, t.TempDir())
	}
	m, err := read("aegiss.domain.transfer.v1", Row{"id": 1})
	must(t, err)
	task := m.Rows["explorations"][0]
	if m.Format != Format || task["turbo_mode"] != false || task["restricted_writes"] != true || m.Warnings["legacy_task_mode"] != 1 || m.Rows["workbench_triggers"][0]["config"].(Row)["turbo_mode"] != nil {
		t.Fatal("unsafe legacy mode fallback")
	}
	for _, task := range []Row{{"id": 1}, {"id": 1, "turbo_mode": "true", "restricted_writes": false}, {"id": 1, "turbo_mode": true, "restricted_writes": true}} {
		if _, err = read(Format, task); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid task mode", task, err)
		}
	}
}
