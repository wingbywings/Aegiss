package settings

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestJevEncryptedStorage(t *testing.T) {
	f := File{Dir: t.TempDir(), Instance: "first"}
	profile := JevInstance{ID: "id", Name: "demo", APIKey: "private-api-key", Proxy: "https://user:private-password@proxy.invalid"}
	if err := f.SaveJev([]JevInstance{profile}); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(Document{Revision: 1, Values: Values{"AEGISS_LLM_MODEL": "other"}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{jevFile, ".settings-key", ".settings.enc"} {
		path := filepath.Join(f.Dir, name)
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("permissions", err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || bytes.Contains(raw, []byte(profile.APIKey)) || bytes.Contains(raw, []byte("private-password")) {
			t.Fatal("plaintext", err)
		}
	}
	fresh := File{Dir: f.Dir, Instance: f.Instance}
	got, err := fresh.LoadJev()
	if err != nil || len(got) != 1 || got[0] != profile {
		t.Fatal("could not reload", err)
	}
	fresh.Instance = "second"
	if _, err := fresh.LoadJev(); err == nil {
		t.Fatal("wrong instance decrypted settings")
	}
	path := filepath.Join(f.Dir, jevFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = f.LoadJev(); err == nil {
		t.Fatal("tampering accepted")
	}
	if err = os.Remove(filepath.Join(f.Dir, ".settings-key")); err != nil {
		t.Fatal(err)
	}
	if err = f.SaveJev([]JevInstance{}); err == nil {
		t.Fatal("silently replaced missing encryption key")
	}
}
