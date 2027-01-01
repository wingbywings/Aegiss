package artifactgit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Entry struct {
	Project, Seq, Artifact                        int64
	Name, Path, Kind, Operation, Digest, Excluded string
	Version                                       int
	At                                            time.Time
	Content                                       []byte `json:"-"`
}

const MaxContentBytes = 8 << 20

var sensitiveName = regexp.MustCompile(`(?i)(wallet|mnemonic|credential|private[._ -]?key|api[._ -]?key|seed[._ -]?phrase|secret|keystore|password|passwd|id_rsa|id_ed25519|id_ecdsa|id_dsa|\.netrc|(^|[/\\.])env($|[./\\])|[.](bgwkey|bgwcred|p12|pfx|pem|key|p8|jks|kdbx|age|gpg|sqlite|sqlite3|db)($|[.]))`)
var sensitiveData = regexp.MustCompile(`(?i)(-----BEGIN [^\r\n-]*PRIVATE KEY[^\r\n-]*-----|enc:v1:|age-encryption\.org/v1|(?:api[_-]?key|private[_-]?key|priv[_-]?key|mnemonic|seed[_ -]?phrase|secret[_-]?key|access[_-]?token|password|passphrase)["']?\s*[:=]\s*["']?[^\s"'}]+|(?:private|secret|priv|seed|wallet)[^\r\n]{0,32}\b(?:0x)?[0-9a-f]{64}\b|bearer\s+[a-z0-9._-]{8,}|authorization\s*:\s*basic\s+[a-z0-9+/=]{8,}|\bext_[A-Za-z0-9_-]{40,}|\b(?:sk-|sk_live_|sk_test_|ghp_|github_pat_|AKIA|xox[bpas]-|AIza)[a-zA-Z0-9_-]{12,}|\bxprv[1-9A-HJ-NP-Za-km-z]{80,})`)

// SensitiveContent applies the content checks independently of the Git size policy.
func SensitiveContent(data []byte) bool {
	return bytes.Contains(data, []byte("BGWKEY")) || sensitiveData.Match(data)
}

// Exclusion returns a stable reason code, never the matched input.
func Exclusion(name, path, kind string, data []byte) string {
	if len(name)+len(path)+len(kind) > 64<<10 || len(data) > MaxContentBytes {
		return "oversize"
	}
	for _, v := range []string{name, path, kind} {
		if sensitiveName.MatchString(v) || sensitiveData.MatchString(v) {
			return "sensitive-metadata"
		}
	}
	if SensitiveContent(data) {
		return "sensitive-content"
	}
	return ""
}

func (e Entry) manifest() ([]byte, error) {
	if e.Project <= 0 || e.Seq <= 0 || e.Artifact <= 0 || e.Version < 0 {
		return nil, errors.New("invalid event identity")
	}
	switch e.Operation {
	case "publish", "meta", "withdraw":
	default:
		return nil, errors.New("invalid artifact operation")
	}
	e.At = e.At.UTC()
	digest := strings.TrimPrefix(strings.ToLower(e.Digest), "sha256:")
	if digest != "" {
		if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 {
			return nil, errors.New("invalid artifact SHA-256")
		}
	}
	if (e.Operation != "withdraw" && e.Excluded == "") || (len(e.Content) > 0 && e.Digest != "") {
		sum := sha256.Sum256(e.Content)
		if hex.EncodeToString(sum[:]) != digest {
			return nil, errors.New("artifact SHA-256 mismatch")
		}
	}
	if e.Operation != "withdraw" && e.Excluded == "" && Exclusion(e.Name, e.Path, e.Kind, e.Content) != "" {
		return nil, errors.New("sensitive or oversized artifact requires exclusion")
	}
	if e.Excluded != "" || Exclusion(e.Name, e.Path, e.Kind, nil) != "" || e.Operation == "withdraw" {
		// No untrusted path, free text or caller-provided reason in the safe manifest.
		e.Name, e.Path, e.Kind = "", "", ""
		switch e.Excluded {
		case "", "oversize", "sensitive-content", "sensitive-metadata":
		default:
			e.Excluded = "excluded"
		}
	}
	return json.Marshal(e)
}

var fileKey = regexp.MustCompile(`^[1-9][0-9]*[.](json|blob)$`)

// Rebuild the flat snapshot using numeric keys only. Names supplied by the
// project are data in the JSON manifest, never Git paths or command options.
func (r repository) snapshot(ctx context.Context, e Entry, parent string, manifest []byte, write bool) (string, error) {
	entries := map[string]string{}
	if parent != "" {
		raw, err := r.git(ctx, nil, "ls-tree", "-z", parent)
		if err != nil {
			return "", err
		}
		for _, line := range bytes.Split(raw, []byte{0}) {
			if len(line) == 0 {
				continue
			}
			header, key, ok := strings.Cut(string(line), "\t")
			oid := strings.TrimPrefix(header, "100644 blob ")
			if !ok || !validID(oid) || !fileKey.MatchString(key) {
				return "", errors.New("unexpected artifact tree entry")
			}
			entries[key] = oid
		}
	}
	key := strconv.FormatInt(e.Artifact, 10)
	delete(entries, key+".blob")
	delete(entries, key+".json")
	if e.Operation != "withdraw" {
		id, err := r.object(ctx, "blob", manifest, write)
		if err != nil {
			return "", err
		}
		entries[key+".json"] = id
		if e.Excluded == "" {
			id, err = r.object(ctx, "blob", e.Content, write)
			if err != nil {
				return "", err
			}
			entries[key+".blob"] = id
		}
	}
	keys := make([]string, 0, len(entries))
	for name := range entries {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	var tree bytes.Buffer
	for _, name := range keys {
		tree.WriteString("100644 " + name)
		tree.WriteByte(0)
		id, _ := hex.DecodeString(entries[name])
		tree.Write(id)
	}
	treeID, err := r.object(ctx, "tree", tree.Bytes(), write)
	if err != nil {
		return "", err
	}
	var commit bytes.Buffer
	fmt.Fprintf(&commit, "tree %s\n", treeID)
	if parent != "" {
		fmt.Fprintf(&commit, "parent %s\n", parent)
	}
	stamp := fmt.Sprintf("Aegiss <artifacts@localhost> %d +0000", max(int64(0), e.At.Unix()))
	fmt.Fprintf(&commit, "author %s\ncommitter %s\n\n%s\n", stamp, stamp, manifest)
	return r.object(ctx, "commit", commit.Bytes(), write)
}

// Apply advances main only from parent. A replay of the current commit is a
// no-op, including after a crash between update-ref and database bookkeeping.
func Apply(ctx context.Context, dataDir string, e Entry, parent string) (string, error) {
	return ApplyExpected(ctx, dataDir, e, parent, "")
}

// ApplyExpected validates recorded history before advancing the reference.
func ApplyExpected(ctx context.Context, dataDir string, e Entry, parent, expected string) (string, error) {
	if parent != "" && !validID(parent) {
		return "", errors.New("invalid parent")
	}
	manifest, err := e.manifest()
	if err != nil {
		return "", err
	}
	r, err := openRepo(dataDir, e.Project, true)
	if err != nil {
		return "", err
	}
	head, err := r.head(ctx)
	if err != nil {
		return "", err
	}
	if head != parent {
		if expected != "" && head != expected {
			return "", errors.New("unexpected replay head")
		}
		if err := Verify(ctx, dataDir, e, parent, head); err == nil {
			return head, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("artifact git head conflict")
	}
	oid, err := r.snapshot(ctx, e, parent, manifest, true)
	if err != nil {
		return "", err
	}
	if expected != "" && oid != expected {
		return "", errors.New("restored commit mismatch")
	}
	if parent == "" {
		parent = zeroOID
	}
	if _, err = r.git(ctx, nil, "update-ref", "--no-deref", mainRef, oid, parent); err != nil {
		if current, readErr := r.head(ctx); readErr != nil || current != oid {
			return "", fmt.Errorf("artifact git head conflict: %w", err)
		}
	}
	return oid, nil
}

// Verify independently rebuilds each expected object without writing to Git.
// Historical commits need not be at the branch tip.
func Verify(ctx context.Context, dataDir string, e Entry, parent, oid string) error {
	if !validID(oid) || (parent != "" && !validID(parent)) {
		return errors.New("invalid git object ID")
	}
	manifest, err := e.manifest()
	if err != nil {
		return err
	}
	r, err := openRepo(dataDir, e.Project, false)
	if err != nil {
		return err
	}
	if r == "" {
		return errors.New("artifact repository missing")
	}
	expected, err := r.snapshot(ctx, e, parent, manifest, false)
	if err != nil {
		return err
	}
	if expected != oid {
		return errors.New("artifact commit mismatch")
	}
	return nil
}
