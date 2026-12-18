// Package settings holds instance-wide Web configuration. Process environment
// values are resolved separately and are never written to the settings file.
package settings

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type File struct {
	Dir, Instance string
}

type Document struct {
	Webhooks map[int64][32]byte `json:"webhooks,omitempty"`
	Revision int                `json:"revision"`
	Values   Values             `json:"values"`
}

// CredentialKey keeps the vault key portable across database restores. It is
// independent of the instance-bound Web settings and their encryption key.
func (f File) CredentialKey(create bool) (string, error) {
	path := filepath.Join(f.Dir, ".credential-key")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return "", nil
		}
		var raw [32]byte
		rand.Read(raw[:])
		defer clear(raw[:])
		encoded := base64.StdEncoding.AppendEncode(nil, raw[:])
		defer clear(encoded)
		// Concurrent starts must all use the key that won the exclusive link.
		if err := writePrivate(path, encoded, true); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 64 {
		return "", errors.New("invalid .credential-key file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	defer clear(data)
	key := strings.TrimRight(string(data), "\r\n")
	if key == "" {
		return "", errors.New("empty .credential-key file")
	}
	return key, nil
}

func (f File) cipher(create bool) (cipher.AEAD, error) {
	path := filepath.Join(f.Dir, ".settings-key")
	raw, err := os.ReadFile(path)
	if create && errors.Is(err, os.ErrNotExist) {
		// The two encrypted documents share a key. Never replace a lost key
		// while either document still exists.
		for _, name := range []string{".settings.enc", jevFile} {
			if _, statErr := os.Lstat(filepath.Join(f.Dir, name)); !errors.Is(statErr, os.ErrNotExist) {
				return nil, errors.New("cannot load instance settings key")
			}
		}
		raw = make([]byte, 32)
		rand.Read(raw)
		err = writePrivate(path, raw, true)
		if errors.Is(err, os.ErrExist) {
			clear(raw)
			return f.cipher(false)
		}
	}
	defer clear(raw)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("cannot load instance settings key")
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (f File) Load() (Document, error) {
	var d Document
	data, err := os.ReadFile(filepath.Join(f.Dir, ".settings.enc"))
	if errors.Is(err, os.ErrNotExist) {
		return Document{Values: Values{}}, nil
	}
	if err != nil {
		return d, err
	}
	c, err := f.cipher(false)
	if err != nil {
		return d, err
	}
	raw, err := c.Open(nil, nil, data, []byte(f.Instance))
	defer clear(raw)
	if err != nil || json.Unmarshal(raw, &d) != nil || d.Values == nil || d.Revision < 1 {
		return Document{}, errors.New("cannot decrypt instance settings")
	}
	retireConnectors(d.Values)
	return d, nil
}

// Preserve only the settings used by scoped Playwright sessions. They are
// deployment settings, not resource bindings or user-editable snapshot sources.
var playwrightKeys = map[string]string{
	"AEGISS_BROWSER_RESOURCE_PROJECT":  "AEGISS_PLAYWRIGHT_PROJECT",
	"AEGISS_BROWSER_RESOURCE_IMAGE_ID": "AEGISS_PLAYWRIGHT_IMAGE_ID",
	"AEGISS_BROWSER_LIVE_URL":          "AEGISS_PLAYWRIGHT_URL",
	"AEGISS_BROWSER_LIVE_PATHS":        "AEGISS_PLAYWRIGHT_PATHS",
	"AEGISS_BROWSER_LIVE_CA_FILE":      "AEGISS_PLAYWRIGHT_CA_FILE",
}

func playwrightEnv(old, key string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return os.Getenv(old)
}

// Older encrypted documents are pruned in memory and on the next normal save.
func retireConnectors(values Values) {
	delete(values, "AEGISS_DIAGNOSTICS_TOKEN")
	if legacyProxy := strings.TrimSpace(values["AEGISS_WEBSEARCH_PROXY"]); legacyProxy != "" && strings.TrimSpace(values["AEGISS_GLOBAL_PROXY"]) == "" {
		values["AEGISS_GLOBAL_PROXY"] = legacyProxy
	}
	delete(values, "AEGISS_WEBSEARCH_PROXY")
	for old, key := range playwrightKeys {
		if values[old] != "" && values[key] == "" {
			values[key] = values[old]
		}
	}
	for key := range values {
		switch key {
		case "AEGISS_GIT_WORKSPACES", "AEGISS_GIT_DIRECT", "AEGISS_DIRECTORY_PROJECT", "AEGISS_DIRECTORY_ROOT",
			"AEGISS_APP_VERIFIER_IMAGE_ID", "AEGISS_SOURCE_VERIFIER_IMAGE_ID", "AEGISS_EVOLUTION_VERIFIER_IMAGE_ID", "AEGISS_EXPERIMENT_VERIFIER_IMAGE_ID":
			delete(values, key)
		case "AEGISS_FILE_RUNNER", "AEGISS_FILE_WORKER_IMAGE", "AEGISS_LOCAL_FILE_WORKER", "AEGISS_MANAGED_RUNNER_PROJECT":
			delete(values, key)
		}
		for _, prefix := range []string{"CHANNEL", "SSH", "BROWSER_LIVE", "HTTP_RESOURCE", "DEVICE_RESOURCE", "POSTGRES_RESOURCE", "MYSQL_RESOURCE", "SQLITE_RESOURCE", "SCRIPT_RESOURCE", "PLUGIN_RESOURCE", "BROWSER_RESOURCE"} {
			if strings.HasPrefix(key, "AEGISS_"+prefix+"_") {
				delete(values, key)
				break
			}
		}
	}
}

func (f File) Save(d Document) error {
	c, err := f.cipher(d.Revision == 1)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	defer clear(raw)
	return writePrivate(filepath.Join(f.Dir, ".settings.enc"), c.Seal(nil, nil, raw, []byte(f.Instance)), false)
}

func writePrivate(path string, data []byte, exclusive bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if exclusive {
		return os.Link(tmp.Name(), path)
	}
	return os.Rename(tmp.Name(), path)
}
