package artifactgit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func sample() Entry {
	raw := []byte("public snapshot\n")
	return Entry{Project: 12, Artifact: 9, Name: "--upload-pack=oops", Path: "../../bad\nfile", Kind: "text", Operation: "publish", At: time.Unix(1731200000, 7), Seq: 1, Version: 1, Digest: fmt.Sprintf("%x", sha256.Sum256(raw)), Content: raw}
}

func TestHistory(t *testing.T) {
	ctx := t.Context()
	d := t.TempDir()
	e := sample()
	if head, err := Head(ctx, d, e.Project); err != nil || head != "" {
		t.Fatal(head, err)
	}
	first, err := Apply(ctx, d, e, "")
	if err != nil {
		t.Fatal(err)
	}
	if second, err := Apply(ctx, t.TempDir(), e, ""); err != nil || first != second {
		t.Fatal(second, err)
	}
	if replay, err := Apply(ctx, d, e, ""); err != nil || replay != first {
		t.Fatal(replay, err)
	}
	if err := Verify(ctx, d, e, "", first); err != nil {
		t.Fatal(err)
	}
	if h, err := Head(ctx, d, 13); err != nil || h != "" {
		t.Fatal(h, err)
	}
	r, _ := openRepo(d, 12, false)
	if b, err := r.git(ctx, nil, "show", first+":9.blob"); err != nil || !bytes.Equal(e.Content, b) {
		t.Fatal(string(b), err)
	}
	e.Operation = "meta"
	e.Seq++
	e.Name = "revised"
	if _, err := Apply(ctx, d, e, ""); err == nil {
		t.Fatal("stale parent accepted")
	}
	second, err := Apply(ctx, d, e, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, d, e, first, second); err != nil {
		t.Fatal(err)
	}
	e.Name = "tampered"
	if err := Verify(ctx, d, e, first, second); err == nil {
		t.Fatal("forged metadata")
	}
	e.Operation = "withdraw"
	e.Seq++
	e.Content = nil
	third, err := Apply(ctx, d, e, second)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, d, e, second, third); err != nil {
		t.Fatal(err)
	}
	if b, err := r.git(ctx, nil, "ls-tree", third); err != nil || len(b) != 0 {
		t.Fatal(string(b), err)
	}
	if b, err := r.git(ctx, nil, "fsck", "--strict"); err != nil {
		t.Fatal(string(b), err)
	}
}

func TestExclusions(t *testing.T) {
	for _, str := range []string{"sample.bgwkey", "wallet", "private_key", "id_ecdsa", ".netrc", "key.p8", "BGWKEY\x00\x01", "enc:v1:abc", "-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN PGP PRIVATE KEY BLOCK-----", "api_key=x", "mnemonic: test", "ext_" + strings.Repeat("a", 43), "sk_live_1234567890abcdef", "Authorization: Basic dXNlcjpwYXNz", "private = 0x" + strings.Repeat("ab", 32)} {
		if Exclusion(str, "", "", nil) == "" && Exclusion("", "", "", []byte(str)) == "" {
			t.Errorf("missed %s", str)
		}
	}
	// Public SHA-256 digests, rules_digest, and EVM tx hashes must not be falsely excluded.
	publicJSON := fmt.Sprintf(`{"rules_digest":"%s","tx_hash":"0x%s","condition_id":"0x%s"}`, strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32))
	if reason := Exclusion("pair.json", "pair.json", "file", []byte(publicJSON)); reason != "" {
		t.Fatalf("public hashes falsely excluded: %s", reason)
	}
	if Exclusion("", "", "", make([]byte, MaxContentBytes+1)) == "" {
		t.Fatal("oversize")
	}
	ctx := t.Context()
	d := t.TempDir()
	e := sample()
	e.Content = []byte("BGWKEY confidential bytes")
	e.Name = "secret-note"
	e.Digest = fmt.Sprintf("%x", sha256.Sum256(e.Content))
	if _, err := Apply(ctx, d, e, ""); err == nil {
		t.Fatal("unsafe content")
	}
	e.Excluded = "private"
	id, err := Apply(ctx, d, e, "")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := openRepo(d, e.Project, false)
	b, err := r.git(ctx, nil, "show", id+":9.json")
	if err != nil || bytes.Contains(b, []byte(e.Name)) || bytes.Contains(b, e.Content) {
		t.Fatal(string(b), err)
	}
	if _, err := r.git(ctx, nil, "show", id+":9.blob"); err == nil {
		t.Fatal("excluded content stored")
	}
	if err := Verify(ctx, d, e, "", id); err != nil {
		t.Fatal(err)
	}
}

func TestRejectUnsafeInputs(t *testing.T) {
	d := t.TempDir()
	e := sample()
	if _, err := Apply(t.Context(), d, e, "--help"); err == nil {
		t.Fatal("bad parent")
	}
	e.Content = []byte("tampered")
	if _, err := Apply(t.Context(), d, e, ""); err == nil {
		t.Fatal("digest mismatch")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(d, "domain-git")); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(t.Context(), d, sample(), ""); err == nil {
		t.Fatal("unsafe root")
	}
}

func TestCAS(t *testing.T) {
	d := t.TempDir()
	ctx := context.Background()
	e := sample()
	first, err := Apply(ctx, d, e, "")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	winners := make(chan string, 2)
	for i := int64(2); i <= 3; i++ {
		wg.Go(func() {
			next := e
			next.Seq = i
			next.Artifact = i
			if id, err := Apply(ctx, d, next, first); err == nil {
				winners <- id
			} else if !strings.Contains(err.Error(), "conflict") {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatal("expected one winner")
	}
	if h, err := Head(ctx, d, e.Project); err != nil || h != <-winners {
		t.Fatal(h, err)
	}
}

func TestConfigIsolationAndObjectTampering(t *testing.T) {
	ctx := t.Context()
	d := t.TempDir()
	e := sample()
	t.Setenv("GIT_DIR", filepath.Join(d, "untrusted"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.bare")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	id, err := Apply(ctx, d, e, "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := openRepo(d, e.Project, false)
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(string(r), "config")
	if err := os.WriteFile(config, []byte("[remote \"origin\"]\nurl = file:///invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, d, e, id); err == nil {
		t.Fatal("local Git configuration accepted")
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	raw, err := r.git(ctx, nil, "rev-parse", id+":9.blob")
	if err != nil {
		t.Fatal(err)
	}
	blob := strings.TrimSpace(string(raw))
	if err := os.Remove(filepath.Join(string(r), "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, d, e, "", id); err == nil {
		t.Fatal("missing object accepted")
	}
	if _, err := Apply(ctx, d, e, ""); err == nil {
		t.Fatal("corrupt replay accepted")
	}
}

func TestProposalAndTagAreImmutable(t *testing.T) {
	d := t.TempDir()
	ctx := t.Context()
	e := sample()
	branch, err := Propose(ctx, d, e, "")
	if err != nil {
		t.Fatal(err)
	}
	if h, err := Head(ctx, d, e.Project); err != nil || h != "" {
		t.Fatal(h, err)
	}
	if replay, err := Propose(ctx, d, e, ""); err != nil || replay != branch {
		t.Fatal(replay, err)
	}
	e.Name = "replaced"
	if _, err := Propose(ctx, d, e, ""); err == nil {
		t.Fatal("moved branch")
	}
	main, err := Apply(ctx, d, e, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := Tag(ctx, d, e.Project, e.Seq, main); err != nil {
		t.Fatal(err)
	}
	if err := Tag(ctx, d, e.Project, e.Seq, main); err != nil {
		t.Fatal(err)
	}
	if err := Tag(ctx, d, e.Project, e.Seq, branch); err == nil {
		t.Fatal("moved tag")
	}
	e.Seq++
	second, err := Propose(ctx, d, e, main)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, d, e, main, second); err != nil {
		t.Fatal(err)
	}
	r, _ := openRepo(d, e.Project, false)
	for ref, want := range map[string]string{"refs/heads/task-9-1": branch, "refs/heads/task-9-2": second, "refs/tags/version-1": main, mainRef: main} {
		raw, err := r.git(ctx, nil, "rev-parse", "--verify", ref)
		if err != nil || strings.TrimSpace(string(raw)) != want {
			t.Fatal(ref, string(raw), err)
		}
	}
}
