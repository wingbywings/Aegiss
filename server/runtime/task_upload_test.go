package runtimeapi

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func parseTaskFiles(t *testing.T, dir string, names ...string) (*taskUpload, error) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, name := range names {
		part, err := w.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte("file body")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return (&aegissAPI{}).readTaskUpload(httptest.NewRecorder(), req, dir, nil)
}

func TestTaskUploadValidation(t *testing.T) {
	for _, name := range []string{"", "../input", "a/b", "a\\b", ".env", ".ENV.local", ".git", "file:ads", " .hidden"} {
		if _, err := parseTaskFiles(t, "", name); !errors.Is(err, errTaskPath) {
			t.Errorf("unexpected error for %q: %v", name, err)
		}
	}
	if _, err := parseTaskFiles(t, "../unsafe", "sample"); !errors.Is(err, errTaskPath) {
		t.Fatal(err)
	}
	if _, err := parseTaskFiles(t, "", "sample", "sample"); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	var names []string
	for i := 0; i <= maxTaskFiles; i++ {
		names = append(names, fmt.Sprint(i))
	}
	if _, err := parseTaskFiles(t, "", names...); !errors.Is(err, errTaskLimit) {
		t.Fatal(err)
	}
}

func TestTaskUploadInstallAndRollback(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "inputs")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b, err := parseTaskFiles(t, "inputs", "原件.docx", "ok.txt")
	if err != nil {
		t.Fatal(err)
	}
	if b.Files[0].Warning != "invalid_document" || b.Files[0].TextPath != "" {
		t.Fatal(b.Files)
	}
	err = b.install(t.Context(), root)
	b.finish(false)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatalf("rollback: %v %v", entries, err)
	}
	b, err = parseTaskFiles(t, "inputs", "原件.docx", "ok.txt")
	if err != nil {
		t.Fatal(err)
	}
	err = b.install(t.Context(), root)
	b.finish(err == nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "原件.docx")); err != nil || string(data) != "file body" {
		t.Fatalf("original: %q %v", data, err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	b, err = parseTaskFiles(t, "link", "test.txt")
	if err != nil {
		t.Fatal(err)
	}
	err = b.install(t.Context(), root)
	b.finish(err == nil)
	if !errors.Is(err, errTaskPath) {
		t.Fatalf("symlink: %v", err)
	}
}
