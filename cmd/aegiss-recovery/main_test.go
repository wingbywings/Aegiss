package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

func TestGenerateIdentity(t *testing.T) {
	if err := generateIdentity(""); err == nil {
		t.Fatal("expected error for empty output path")
	}

	path := filepath.Join(t.TempDir(), "backup.key")
	if err := generateIdentity(path); err != nil {
		t.Fatalf("generateIdentity failed: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key permissions = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := age.ParseX25519Identity(strings.TrimSpace(string(raw))); err != nil {
		t.Fatalf("generated file is not a valid age identity: %v", err)
	}

	// Must refuse to overwrite existing identity file
	if err := generateIdentity(path); err == nil {
		t.Fatal("expected error when overwriting existing identity file")
	}
}

func TestRunArgumentValidation(t *testing.T) {
	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })

	cases := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"missing_command", []string{"aegiss-recovery"}, true},
		{"unknown_command", []string{"aegiss-recovery", "nope"}, true},
		{"unexpected_positional", []string{"aegiss-recovery", "keygen", "extra"}, true},
		{"missing_data_dir", []string{"aegiss-recovery", "inventory"}, true},
		{"help_flag", []string{"aegiss-recovery", "keygen", "-h"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AEGISS_DATA_DIR", "")
			os.Args = tc.args
			err := run()
			if (err != nil) != tc.wantErr {
				t.Fatalf("run(%v) err = %v, wantErr=%v", tc.args, err, tc.wantErr)
			}
		})
	}
}
