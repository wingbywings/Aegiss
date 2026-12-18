package runstore

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/credential"
)

func TestCredentialIsolationRotationAndStorage(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if used, err := store.HasCredentialData(ctx); err != nil || used {
		t.Fatal("unexpected credential history in a fresh database")
	}
	if err := store.SetInitialPassword(ctx, []byte("test")); err != nil {
		t.Fatal(err)
	}
	first, err := store.CreateProject(ctx, "First", "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateProject(ctx, "Second", "second")
	if err != nil {
		t.Fatal(err)
	}
	vault, err := credential.FromKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{12}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	initial := []byte("initial-test-only--p04-marker")
	current := []byte("rotated-test-only--p04-marker")
	item, err := store.CreateCredential(ctx, vault, first.ID, "Service token", "http.bearer", initial, "create")
	if err != nil {
		t.Fatal(err)
	}
	same, err := store.CreateCredential(ctx, vault, first.ID, "Service token", "http.bearer", initial, "create")
	if err != nil || same.ID != item.ID {
		t.Fatalf("credential creation replay: %+v %v", same, err)
	}
	if _, err := store.CreateCredential(ctx, vault, first.ID, "Service token", "http.bearer", current, "create"); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("credential creation request changed: %v", err)
	}
	var ciphertext, requestHash []byte
	if err := pool.QueryRowContext(ctx, `SELECT c.ciphertext,k.request_hash FROM public.project_credentials c
  JOIN public.request_keys k ON k.project_id=c.project_id AND k.effect_id=c.id WHERE c.id=$1 AND k.action='create-credential'`, item.ID).Scan(&ciphertext, &requestHash); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, initial) || bytes.Contains(requestHash, initial) {
		t.Fatal("secret stored in cleartext")
	}
	ref := credential.Reference{ProjectID: first.ID, ID: item.ID, Version: item.Version, Purpose: item.Purpose}
	value, err := store.ResolveCredential(ctx, vault, ref)
	if err != nil || !bytes.Equal(value.Bytes(), initial) {
		t.Fatal("connector could not resolve the authorized version")
	}
	value.Clear()
	other := ref
	other.ProjectID = second.ID
	if _, err := store.ResolveCredential(ctx, vault, other); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatal("other project could resolve secret")
	}
	other = ref
	other.Purpose = "database.password"
	if _, err := store.ResolveCredential(ctx, vault, other); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatal("different purpose could resolve secret")
	}
	rotated, err := store.RotateCredential(ctx, vault, first.ID, item.ID, item.Version, current)
	if err != nil || rotated.Version != item.Version+1 {
		t.Fatalf("rotate: %+v %v", rotated, err)
	}
	if _, err := store.ResolveCredential(ctx, vault, ref); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatal("rotated version still available")
	}
	ref.Version = rotated.Version
	value, err = store.ResolveCredential(ctx, vault, ref)
	if err != nil || !bytes.Equal(value.Bytes(), current) {
		t.Fatal("new credential not available")
	}
	value.Clear()
	items, err := store.ListCredentials(ctx, first.ID, 0, 50)
	if err != nil || len(items) != 1 {
		t.Fatalf("list: %+v %v", items, err)
	}
	encoded, err := json.Marshal(items)
	if err != nil || strings.Contains(string(encoded), "p04-marker") {
		t.Fatal("credential list exposed secret")
	}
	revoked, err := store.RevokeCredential(ctx, vault, first.ID, item.ID, ref.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveCredential(ctx, vault, ref); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatal("revoked version still available")
	}
	withHistory := string(initial) + " | " + base64.StdEncoding.EncodeToString(current)
	redacted, err := store.RedactProjectText(ctx, vault, first.ID, withHistory)
	if err != nil || redacted != "[REDACTED] | [REDACTED]" {
		t.Fatalf("rotated or revoked marker passed sanitization: %v", err)
	}
	foreign, err := store.RedactProjectText(ctx, vault, second.ID, withHistory)
	if err != nil || foreign != withHistory {
		t.Fatal("redaction reused another project's credentials")
	}
	wrong, err := credential.FromKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{13}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RedactProjectText(ctx, wrong, first.ID, withHistory); !errors.Is(err, credential.ErrUnreadable) {
		t.Fatal("incorrect vault key could bypass historical redaction")
	}
	if used, err := store.HasCredentialData(ctx); err != nil || !used {
		t.Fatal("revocation allowed a replacement key")
	}
	if err := store.DeleteCredential(ctx, vault, first.ID, item.ID, ref.Version); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("delete with pre-revocation version: %v", err)
	}
	if err := store.DeleteCredential(ctx, vault, first.ID, item.ID, revoked.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCredential(ctx, vault, first.ID, item.Name, item.Purpose, initial, "create"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("replay of deleted credential: %v", err)
	}
	replacement, err := store.CreateCredential(ctx, vault, first.ID, item.Name, item.Purpose, current, "replacement")
	if err != nil || replacement.ID == item.ID {
		t.Fatalf("reuse deleted credential name: %+v %v", replacement, err)
	}
	if err := store.DeleteCredential(ctx, vault, second.ID, replacement.ID, replacement.Version); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-project deletion: %v", err)
	}
	if err := store.DeleteCredential(ctx, vault, first.ID, replacement.ID, replacement.Version); err != nil {
		t.Fatal(err)
	}
	ref.ID, ref.Version = replacement.ID, replacement.Version
	if _, err := store.ResolveCredential(ctx, vault, ref); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatal("deleted credential still available")
	}
	if items, err := store.ListCredentials(ctx, first.ID, 0, 50); err != nil || len(items) != 0 {
		t.Fatalf("credentials after deletion: %+v %v", items, err)
	}
	if redacted, err := store.RedactProjectText(ctx, vault, first.ID, withHistory); err != nil || redacted != "[REDACTED] | [REDACTED]" {
		t.Fatalf("credential history lost after deletion: %v", err)
	}
	if err := store.CheckCredentialVault(ctx, wrong); !errors.Is(err, credential.ErrUnreadable) {
		t.Fatal("incorrect key accepted for historical fingerprints")
	}
	if err := store.CheckCredentialVault(ctx, vault); err != nil {
		t.Fatal(err)
	}
}
